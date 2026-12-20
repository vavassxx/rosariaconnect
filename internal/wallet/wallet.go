// Package wallet implements cross-platform RosariaConnect key derivation,
// encrypted backups, UTXO/transaction tracking (unconfirmed/confirmed/reorged),
// and opt-in local service sniffing (disabled by default).
package wallet

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"sync"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
	"golang.org/x/crypto/argon2"
)

const (
	backupAAD        = "RosariaConnect-Wallet-Backup-v1"
	backupKDFTime    = 2
	backupKDFMemKiB  = 16 * 1024
	backupKDFThreads = 1
)

var (
	ErrInvalidSeed       = errors.New("wallet: invalid seed or checksum")
	ErrInvalidPassphrase = errors.New("wallet: empty passphrase or decryption failed")
	ErrInsufficientFunds = errors.New("wallet: insufficient confirmed funds")
)

// TxStatus represents the confirmation state of a wallet transaction.
type TxStatus string

const (
	TxStatusUnconfirmed TxStatus = "unconfirmed"
	TxStatusConfirmed   TxStatus = "confirmed"
	TxStatusReorged     TxStatus = "reorged"
)

// ChainSource is the minimal read-only chain interface needed by the wallet.
type ChainSource interface {
	Tip() (uint64, types.Hash)
	GetBlockByHeight(height uint64) (types.Block, error)
}

// TrackedTx records the status and confirmation count of a transaction touching the wallet.
type TrackedTx struct {
	TxID          types.Hash `json:"txid"`
	Status        TxStatus   `json:"status"`
	Confirmations uint64     `json:"confirmations"`
	BlockHeight   uint64     `json:"block_height,omitempty"`
	BlockHash     types.Hash `json:"block_hash,omitempty"`
}

// EncryptedBackup holds an Argon2id + AES-256-GCM encrypted wallet seed.
type EncryptedBackup struct {
	Version    uint32 `json:"version"`
	NetworkID  uint32 `json:"network_id"`
	SaltHex    string `json:"salt_hex"`
	NonceHex   string `json:"nonce_hex"`
	CipherHex  string `json:"cipher_hex"`
	KDFTime    uint32 `json:"kdf_time"`
	KDFMemKiB  uint32 `json:"kdf_mem_kib"`
	KDFThreads uint8  `json:"kdf_threads"`
}

// Summary describes wallet balance and network identity (always pairing ticker with network).
type Summary struct {
	NetworkName string `json:"network_name"`
	Ticker      string `json:"ticker"`
	NetworkID   uint32 `json:"network_id"`
	Balance     uint64 `json:"balance"`
	UTXOCount   int    `json:"utxo_count"`
	TipHeight   uint64 `json:"tip_height"`
	Sniffing    bool   `json:"sniffing"`
}

// FeeQuote describes the exact computed weight and network fee for a candidate transaction.
type FeeQuote struct {
	Inputs          int    `json:"inputs"`
	Outputs         int    `json:"outputs"`
	Weight          uint64 `json:"weight"`
	MinFee          uint64 `json:"min_fee"`
	Fee             uint64 `json:"fee"`
	MinFeePerWeight uint64 `json:"min_fee_per_weight"`
	FeePerWeight    uint64 `json:"fee_per_weight"`
}

// Wallet manages derived keys, UTXOs, transaction statuses, and optional local sniffing.
type Wallet struct {
	mu              sync.Mutex
	seed            [32]byte
	networkID       uint32
	keys            map[[crypto.PubKeySize]byte]*secp256k1.PrivateKey
	pubOrder        [][crypto.PubKeySize]byte
	utxos           map[types.OutPoint]ledger.UTXOEntry
	txs             map[types.Hash]*TrackedTx
	scannedHeight   uint64
	scannedHashes   map[uint64]types.Hash
	sniffingEnabled bool
	sniffedServices map[types.Hash]types.ServiceAnnouncement
}

// NewSeed generates a cryptographically random 32-byte seed and returns it with a
// 4-byte SHA-256 checksum encoded as hex (72 hex chars).
func NewSeed() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return EncodeSeed(raw), nil
}

// EncodeSeed encodes a 32-byte seed with a 4-byte SHA-256 checksum.
func EncodeSeed(raw [32]byte) string {
	sum := sha256.Sum256(raw[:])
	var out [36]byte
	copy(out[:32], raw[:])
	copy(out[32:], sum[:4])
	return hex.EncodeToString(out[:])
}

// DecodeSeed validates the 4-byte checksum and returns the raw 32-byte seed.
func DecodeSeed(seedHex string) ([32]byte, error) {
	var raw [32]byte
	b, err := hex.DecodeString(seedHex)
	if err != nil || len(b) != 36 {
		return raw, ErrInvalidSeed
	}
	sum := sha256.Sum256(b[:32])
	if !hmac.Equal(b[32:], sum[:4]) {
		return raw, ErrInvalidSeed
	}
	copy(raw[:], b[:32])
	return raw, nil
}

// New creates a Wallet from a validated seed string for networkID.
// Sniffing is disabled by default per specification.
func New(seedHex string, networkID uint32) (*Wallet, error) {
	raw, err := DecodeSeed(seedHex)
	if err != nil {
		return nil, err
	}
	w := &Wallet{
		seed:            raw,
		networkID:       networkID,
		keys:            make(map[[crypto.PubKeySize]byte]*secp256k1.PrivateKey),
		utxos:           make(map[types.OutPoint]ledger.UTXOEntry),
		txs:             make(map[types.Hash]*TrackedTx),
		scannedHashes:   make(map[uint64]types.Hash),
		sniffingEnabled: false,
		sniffedServices: make(map[types.Hash]types.ServiceAnnouncement),
	}
	if _, err := w.DeriveAddress(0, 0); err != nil {
		return nil, err
	}
	return w, nil
}

// DeriveAddress deterministically derives and registers a keypair for (account, index).
func (w *Wallet) DeriveAddress(account, index uint32) ([crypto.PubKeySize]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	for counter := uint32(0); counter < 1024; counter++ {
		mac := hmac.New(sha512.New, []byte("RosariaConnect seed"))
		var buf [16]byte
		binary.LittleEndian.PutUint32(buf[0:4], w.networkID)
		binary.LittleEndian.PutUint32(buf[4:8], account)
		binary.LittleEndian.PutUint32(buf[8:12], index)
		binary.LittleEndian.PutUint32(buf[12:16], counter)
		mac.Write(w.seed[:])
		mac.Write(buf[:])
		digest := mac.Sum(nil)

		priv := secp256k1.PrivKeyFromBytes(digest[:32])
		if priv.Key.IsZero() {
			continue
		}
		pub := crypto.PubKeyCompressed(priv)
		if _, exists := w.keys[pub]; !exists {
			w.keys[pub] = priv
			w.pubOrder = append(w.pubOrder, pub)
		}
		return pub, nil
	}
	return [crypto.PubKeySize]byte{}, errors.New("wallet: failed to derive valid secp256k1 key")
}

// PrimaryAddress returns the first derived public key (account 0, index 0).
func (w *Wallet) PrimaryAddress() [crypto.PubKeySize]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.pubOrder[0]
}

// SignAuthChallenge signs an off-chain service authentication challenge with the primary key.
func (w *Wallet) SignAuthChallenge(challenge string) (pubHex, sigHex string, err error) {
	w.mu.Lock()
	pub := w.pubOrder[0]
	priv, ok := w.keys[pub]
	w.mu.Unlock()
	if !ok {
		return "", "", errors.New("wallet: primary key missing")
	}
	digest := crypto.TaggedHash(
		crypto.DomainTag(w.networkID, types.CurrentSchemaVersion, "service-auth"),
		[]byte(challenge),
	)
	sig, err := crypto.Sign(priv, digest)
	if err != nil {
		return "", "", err
	}
	return hex.EncodeToString(pub[:]), hex.EncodeToString(sig[:]), nil
}

// DeriveMessengerKey deterministically derives a dedicated secp256k1 keypair (account 1, index 0)
// for the off-chain E2EE messenger without exposing raw seed bytes.
func (w *Wallet) DeriveMessengerKey() (*secp256k1.PrivateKey, [crypto.PubKeySize]byte, error) {
	pub, err := w.DeriveAddress(1, 0)
	if err != nil {
		return nil, pub, err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.keys[pub], pub, nil
}

// SetSniffing enables or disables local service announcement sniffing (disabled by default).
func (w *Wallet) SetSniffing(enabled bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sniffingEnabled = enabled
	if !enabled {
		clear(w.sniffedServices)
	}
}

// SniffedServices returns locally observed service announcements when sniffing is enabled.
func (w *Wallet) SniffedServices() []types.ServiceAnnouncement {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]types.ServiceAnnouncement, 0, len(w.sniffedServices))
	for _, a := range w.sniffedServices {
		out = append(out, a)
	}
	return out
}

// ExportBackup encrypts the wallet seed with passphrase using Argon2id + AES-256-GCM.
func (w *Wallet) ExportBackup(passphrase string) ([]byte, error) {
	if len(passphrase) == 0 {
		return nil, ErrInvalidPassphrase
	}
	w.mu.Lock()
	seedCopy := w.seed
	netID := w.networkID
	w.mu.Unlock()

	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return nil, err
	}
	key := argon2.IDKey([]byte(passphrase), salt[:], backupKDFTime, backupKDFMemKiB, backupKDFThreads, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	aad := fmt.Sprintf("%s:v2:net=%d:t=%d:m=%d:p=%d", backupAAD, netID, backupKDFTime, backupKDFMemKiB, backupKDFThreads)
	ct := gcm.Seal(nil, nonce, seedCopy[:], []byte(aad))

	bk := EncryptedBackup{
		Version:    2,
		NetworkID:  netID,
		SaltHex:    hex.EncodeToString(salt[:]),
		NonceHex:   hex.EncodeToString(nonce),
		CipherHex:  hex.EncodeToString(ct),
		KDFTime:    backupKDFTime,
		KDFMemKiB:  backupKDFMemKiB,
		KDFThreads: backupKDFThreads,
	}
	return json.Marshal(bk)
}

const (
	minBackupKDFTime    uint32 = 1
	maxBackupKDFTime    uint32 = 16
	minBackupKDFMemKiB  uint32 = 8 * 1024
	maxBackupKDFMemKiB  uint32 = 256 * 1024
	minBackupKDFThreads uint8  = 1
	maxBackupKDFThreads uint8  = 8
)

// RestoreBackup decrypts an EncryptedBackup and reconstructs the Wallet.
func RestoreBackup(backupJSON []byte, passphrase string) (*Wallet, error) {
	if len(passphrase) == 0 {
		return nil, ErrInvalidPassphrase
	}
	var bk EncryptedBackup
	if err := json.Unmarshal(backupJSON, &bk); err != nil || (bk.Version != 1 && bk.Version != 2) {
		return nil, ErrInvalidPassphrase
	}
	if bk.KDFTime < minBackupKDFTime || bk.KDFTime > maxBackupKDFTime ||
		bk.KDFMemKiB < minBackupKDFMemKiB || bk.KDFMemKiB > maxBackupKDFMemKiB ||
		bk.KDFThreads < minBackupKDFThreads || bk.KDFThreads > maxBackupKDFThreads {
		return nil, ErrInvalidPassphrase
	}
	salt, err1 := hex.DecodeString(bk.SaltHex)
	nonce, err2 := hex.DecodeString(bk.NonceHex)
	ct, err3 := hex.DecodeString(bk.CipherHex)
	if err1 != nil || err2 != nil || err3 != nil || len(salt) < 8 {
		return nil, ErrInvalidPassphrase
	}
	key := argon2.IDKey([]byte(passphrase), salt, bk.KDFTime, bk.KDFMemKiB, bk.KDFThreads, 32)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, ErrInvalidPassphrase
	}
	aad := backupAAD
	if bk.Version == 2 {
		aad = fmt.Sprintf("%s:v2:net=%d:t=%d:m=%d:p=%d", backupAAD, bk.NetworkID, bk.KDFTime, bk.KDFMemKiB, bk.KDFThreads)
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte(aad))
	if err != nil || len(plain) != 32 {
		return nil, ErrInvalidPassphrase
	}
	var seed [32]byte
	copy(seed[:], plain)
	return New(EncodeSeed(seed), bk.NetworkID)
}

// Sync updates wallet UTXOs, transaction statuses (including reorg detection),
// and optional service sniffing from src and mempool.
func (w *Wallet) Sync(src ChainSource, pool *mempool.Pool) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	tipH, _ := src.Tip()

	// Detect reorg if any previously scanned block hash no longer matches active chain.
	reorged := false
	if len(w.scannedHashes) > 0 {
		if tipH < w.scannedHeight {
			reorged = true
		} else {
			for h, expectedHash := range w.scannedHashes {
				blk, err := src.GetBlockByHeight(h)
				if errors.Is(err, storage.ErrBlockPruned) {
					// Historical pruned block is immutable; stop tracking its hash without triggering a reorg.
					delete(w.scannedHashes, h)
					continue
				}
				if err != nil || blk.Header.Hash() != expectedHash {
					reorged = true
					break
				}
			}
		}
	}

	if reorged {
		// Mark previously confirmed transactions as reorged until re-confirmed on the new branch.
		for _, t := range w.txs {
			if t.Status == TxStatusConfirmed {
				t.Status = TxStatusReorged
				t.Confirmations = 0
			}
		}
		clear(w.utxos)
		clear(w.scannedHashes)
		clear(w.sniffedServices)
		w.scannedHeight = 0
		if err := w.scanBlockLocked(src, 0); err != nil {
			return err
		}
	}

	startH := uint64(0)
	if len(w.scannedHashes) > 0 {
		startH = w.scannedHeight + 1
	}
	prunedSeen := false
	for h := startH; h <= tipH; h++ {
		if err := w.scanBlockLocked(src, h); err != nil {
			if errors.Is(err, storage.ErrBlockPruned) {
				prunedSeen = true
				continue
			}
			return err
		}
	}

	// If historical blocks were pruned (or on a reorg over a pruned store), hydrate UTXOs directly
	// from the authoritative UTXO set when supported by src so pre-prune balances are never lost.
	if prunedSeen {
		type utxoLister interface {
			ListUTXOsForPubKey(pub [crypto.PubKeySize]byte) []ledger.OwnedUTXO
		}
		if lister, ok := src.(utxoLister); ok {
			clear(w.utxos)
			for pub := range w.keys {
				for _, owned := range lister.ListUTXOsForPubKey(pub) {
					w.utxos[owned.OutPoint] = owned.Entry
				}
			}
		}
	}

	// Update confirmation counts and mempool unconfirmed status.
	for id, t := range w.txs {
		if t.Status == TxStatusConfirmed && tipH >= t.BlockHeight {
			t.Confirmations = tipH - t.BlockHeight + 1
		}
		if pool != nil && pool.Contains(id) && t.Status != TxStatusConfirmed {
			t.Status = TxStatusUnconfirmed
			t.Confirmations = 0
		}
	}
	return nil
}

func (w *Wallet) scanBlockLocked(src ChainSource, height uint64) error {
	blk, err := src.GetBlockByHeight(height)
	if err != nil {
		return err
	}
	blkHash := blk.Header.Hash()
	for i := range blk.Transactions {
		tx := &blk.Transactions[i]
		txid := tx.TxID()
		touchesWallet := false

		if i > 0 {
			for _, in := range tx.Inputs {
				if _, ours := w.utxos[in.PrevOut]; ours {
					delete(w.utxos, in.PrevOut)
					touchesWallet = true
				}
			}
		}
		for vout, out := range tx.Outputs {
			if len(out.RecipientPubKey) != crypto.PubKeySize {
				continue
			}
			var pk [crypto.PubKeySize]byte
			copy(pk[:], out.RecipientPubKey)
			if _, ours := w.keys[pk]; ours {
				w.utxos[types.OutPoint{TxID: txid, Vout: uint32(vout)}] = ledger.UTXOEntry{
					Value:      out.Value,
					PubKey:     pk,
					Height:     height,
					IsCoinbase: i == 0,
					AssetID:    out.AssetID,
				}
				touchesWallet = true
			}
		}

		if touchesWallet {
			w.txs[txid] = &TrackedTx{
				TxID:        txid,
				Status:      TxStatusConfirmed,
				BlockHeight: height,
				BlockHash:   blkHash,
			}
		}

		if w.sniffingEnabled && tx.Type == types.TxTypeServiceAnnouncement {
			var a types.ServiceAnnouncement
			if err := a.UnmarshalCanonical(tx.Payload); err == nil {
				w.sniffedServices[a.ServiceID] = a
			}
		}
	}
	w.scannedHeight = height
	w.scannedHashes[height] = blkHash
	return nil
}

// GetTxStatus returns the tracked status for txid.
func (w *Wallet) GetTxStatus(txid types.Hash) (TrackedTx, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	t, ok := w.txs[txid]
	if !ok {
		return TrackedTx{}, false
	}
	return *t, true
}

// Summary returns the wallet balance paired with full network identity.
func (w *Wallet) Summary() Summary {
	w.mu.Lock()
	defer w.mu.Unlock()
	var bal uint64
	utxoCount := 0
	for _, u := range w.utxos {
		if u.AssetID != (types.Hash{}) {
			continue
		}
		utxoCount++
		sum, carry := bits.Add64(bal, u.Value, 0)
		if carry == 0 {
			bal = sum
		}
	}
	netLabel := "regtest"
	switch w.networkID {
	case types.NetworkMainnet:
		netLabel = "mainnet"
	case types.NetworkTestnet:
		netLabel = "testnet"
	}
	return Summary{
		NetworkName: fmt.Sprintf("RosariaConnect (%s)", netLabel),
		Ticker:      "RSRIA",
		NetworkID:   w.networkID,
		Balance:     bal,
		UTXOCount:   utxoCount,
		TipHeight:   w.scannedHeight,
		Sniffing:    w.sniffingEnabled,
	}
}

// SyncFromRPC fetches live UTXOs and tip height from a remote Core API node.
func (w *Wallet) SyncFromRPC(ctx context.Context, rpcURL, rpcToken string) error {
	pub := w.PrimaryAddress()
	pubHex := hex.EncodeToString(pub[:])
	client := rosaria.NewClient(rpcURL, rpcToken)
	remoteUTXOs, err := client.GetUTXO(ctx, pubHex)
	if err != nil {
		return err
	}
	utxos := make(map[types.OutPoint]ledger.UTXOEntry, len(remoteUTXOs))
	for _, ru := range remoteUTXOs {
		txidBytes, err := hex.DecodeString(ru.TxID)
		if err != nil || len(txidBytes) != 32 {
			continue
		}
		var txid types.Hash
		copy(txid[:], txidBytes)
		var assetID types.Hash
		if ru.AssetID != "" {
			aidBytes, err := hex.DecodeString(ru.AssetID)
			if err != nil || len(aidBytes) != 32 {
				continue
			}
			copy(assetID[:], aidBytes)
		}
		utxos[types.OutPoint{TxID: txid, Vout: ru.Vout}] = ledger.UTXOEntry{
			Value:      ru.Value,
			PubKey:     pub,
			Height:     ru.Height,
			IsCoinbase: ru.IsCoinbase,
			AssetID:    assetID,
		}
	}
	w.LoadExternalUTXOs(utxos)
	if info, err := client.GetNetworkInfo(ctx); err == nil {
		w.mu.Lock()
		w.scannedHeight = info.TipHeight
		w.mu.Unlock()
	}
	return nil
}

// FetchFeeRate queries the remote Core API node for its current and minimum fee-per-weight rates,
// falling back to default mempool policy when offline or unreachable.
func FetchFeeRate(ctx context.Context, rpcURL, rpcToken string) (feePerWeight, minFeePerWeight uint64) {
	defMin := mempool.DefaultConfig().MinRelayFeePerWeight
	if rpcURL == "" {
		return defMin, defMin
	}
	info, err := rosaria.NewClient(rpcURL, rpcToken).EstimateFeeInfo(ctx, 1000)
	if err != nil {
		return defMin, defMin
	}
	minRate := info.MinFeePerWeight
	if minRate == 0 {
		minRate = defMin
	}
	rate := info.FeePerWeight
	if rate == 0 && info.Fee > 0 {
		rate = (info.Fee + 999) / 1000
	}
	if rate < minRate {
		rate = minRate
	}
	return rate, minRate
}

// MinFeeForTx returns the minimum network relay fee for tx at minFeePerWeight.
func MinFeeForTx(tx *types.Tx, minFeePerWeight uint64) uint64 {
	if minFeePerWeight == 0 {
		minFeePerWeight = mempool.DefaultConfig().MinRelayFeePerWeight
	}
	hi, prod := bits.Mul64(minFeePerWeight, weight.TxWeight(tx))
	if hi > 0 {
		return ^uint64(0)
	}
	return prod
}

// LoadExternalUTXOs replaces the wallet's in-memory UTXO set with UTXOs fetched from a
// remote Core API node, enabling light/mobile transfers without a local chain database.
func (w *Wallet) LoadExternalUTXOs(utxos map[types.OutPoint]ledger.UTXOEntry) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.utxos = make(map[types.OutPoint]ledger.UTXOEntry, len(utxos))
	for op, u := range utxos {
		if _, owned := w.keys[u.PubKey]; owned {
			w.utxos[op] = u
		}
	}
}

// CreateTransfer builds, signs, and tracks an unconfirmed TRANSFER transaction
// without exposing private keys to the caller.
func (w *Wallet) CreateTransfer(toPub [crypto.PubKeySize]byte, amount, fee uint64) (types.Tx, error) {
	if err := crypto.ValidatePubKey(toPub[:]); err != nil {
		return types.Tx{}, err
	}
	if amount == 0 {
		return types.Tx{}, errors.New("wallet: amount must be > 0")
	}
	return w.createTxOutputs(types.TxTypeTransfer, []types.TxOutput{{Value: amount, RecipientPubKey: toPub[:]}}, fee, nil)
}

// CreateMultiTransfer builds and signs a single TRANSFER transaction paying multiple outputs
// (used for aggregated relay delivery settlements).
func (w *Wallet) CreateMultiTransfer(outputs []types.TxOutput, fee uint64) (types.Tx, error) {
	if len(outputs) == 0 {
		return types.Tx{}, errors.New("wallet: outputs must be non-empty")
	}
	for _, out := range outputs {
		if out.Value == 0 {
			return types.Tx{}, errors.New("wallet: output value must be > 0")
		}
		if err := crypto.ValidatePubKey(out.RecipientPubKey); err != nil {
			return types.Tx{}, err
		}
	}
	return w.createTxOutputs(types.TxTypeTransfer, outputs, fee, nil)
}

// CreateBurn builds, signs, and tracks an unconfirmed BURN transaction.
func (w *Wallet) CreateBurn(amount, fee uint64, memo string) (types.Tx, error) {
	if len(memo) > 256 {
		return types.Tx{}, errors.New("wallet: burn memo exceeds 256 bytes")
	}
	if amount == 0 {
		return types.Tx{}, errors.New("wallet: amount must be > 0")
	}
	return w.createTxOutputs(types.TxTypeBurn, []types.TxOutput{{Value: amount, RecipientPubKey: nil}}, fee, []byte(memo))
}

// EstimateTransferFee computes the exact weight, minimum network fee, and recommended fee
// for sending amount to toPub using the wallet's currently loaded UTXOs.
func (w *Wallet) EstimateTransferFee(toPub [crypto.PubKeySize]byte, amount, feePerWeight, minFeePerWeight uint64) (FeeQuote, error) {
	if err := crypto.ValidatePubKey(toPub[:]); err != nil {
		return FeeQuote{}, err
	}
	if amount == 0 {
		return FeeQuote{}, errors.New("wallet: amount must be > 0")
	}
	return w.estimateTxOutputsFee(types.TxTypeTransfer, []types.TxOutput{{Value: amount, RecipientPubKey: toPub[:]}}, nil, feePerWeight, minFeePerWeight)
}

// EstimateBurnFee computes the exact weight, minimum network fee, and recommended fee for a BURN tx.
func (w *Wallet) EstimateBurnFee(amount uint64, memo string, feePerWeight, minFeePerWeight uint64) (FeeQuote, error) {
	if len(memo) > 256 {
		return FeeQuote{}, errors.New("wallet: burn memo exceeds 256 bytes")
	}
	if amount == 0 {
		return FeeQuote{}, errors.New("wallet: amount must be > 0")
	}
	return w.estimateTxOutputsFee(types.TxTypeBurn, []types.TxOutput{{Value: amount, RecipientPubKey: nil}}, []byte(memo), feePerWeight, minFeePerWeight)
}

// CreateTransferAuto estimates the exact weight-based fee for the selected UTXOs and signs the TRANSFER tx.
func (w *Wallet) CreateTransferAuto(toPub [crypto.PubKeySize]byte, amount, feePerWeight, minFeePerWeight uint64) (types.Tx, FeeQuote, error) {
	quote, err := w.EstimateTransferFee(toPub, amount, feePerWeight, minFeePerWeight)
	if err != nil {
		return types.Tx{}, FeeQuote{}, err
	}
	tx, err := w.CreateTransfer(toPub, amount, quote.Fee)
	if err != nil {
		return types.Tx{}, FeeQuote{}, err
	}
	return tx, quote, nil
}

// CreateBurnAuto estimates the exact weight-based fee for the selected UTXOs and signs the BURN tx.
func (w *Wallet) CreateBurnAuto(amount uint64, memo string, feePerWeight, minFeePerWeight uint64) (types.Tx, FeeQuote, error) {
	quote, err := w.EstimateBurnFee(amount, memo, feePerWeight, minFeePerWeight)
	if err != nil {
		return types.Tx{}, FeeQuote{}, err
	}
	tx, err := w.CreateBurn(amount, quote.Fee, memo)
	if err != nil {
		return types.Tx{}, FeeQuote{}, err
	}
	return tx, quote, nil
}

type ownedUTXO struct {
	op   types.OutPoint
	u    ledger.UTXOEntry
	priv *secp256k1.PrivateKey
}

func (w *Wallet) sortedNativeUTXOsLocked() []ownedUTXO {
	out := make([]ownedUTXO, 0, len(w.utxos))
	for op, u := range w.utxos {
		if u.AssetID != (types.Hash{}) {
			continue
		}
		priv, ok := w.keys[u.PubKey]
		if !ok {
			continue
		}
		out = append(out, ownedUTXO{op: op, u: u, priv: priv})
	}
	// Deterministic largest-first selection minimizes input count and tx weight.
	sort.Slice(out, func(i, j int) bool {
		if out[i].u.Value != out[j].u.Value {
			return out[i].u.Value > out[j].u.Value
		}
		if c := bytes.Compare(out[i].op.TxID[:], out[j].op.TxID[:]); c != 0 {
			return c < 0
		}
		return out[i].op.Vout < out[j].op.Vout
	})
	return out
}

func (w *Wallet) estimateTxOutputsFee(txType types.TxType, baseOutputs []types.TxOutput, payload []byte, feePerWeight, minFeePerWeight uint64) (FeeQuote, error) {
	defMin := mempool.DefaultConfig().MinRelayFeePerWeight
	if minFeePerWeight == 0 {
		minFeePerWeight = defMin
	}
	if feePerWeight < minFeePerWeight {
		feePerWeight = minFeePerWeight
	}
	var totalOut uint64
	for _, out := range baseOutputs {
		sum, carry := bits.Add64(totalOut, out.Value, 0)
		if carry != 0 {
			return FeeQuote{}, errors.New("wallet: output sum overflow")
		}
		totalOut = sum
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	candidates := w.sortedNativeUTXOsLocked()
	if len(candidates) == 0 {
		return FeeQuote{}, fmt.Errorf("%w: have 0, need > %d", ErrInsufficientFunds, totalOut)
	}

	var dummySig [crypto.SignatureSize]byte
	changePub := w.pubOrder[0]
	var estFee uint64
	var lastQuote FeeQuote

	maxIter := len(candidates) + 4
	if maxIter < 8 {
		maxIter = 8
	}
	for iter := 0; iter < maxIter; iter++ {
		needed, carry := bits.Add64(totalOut, estFee, 0)
		if carry != 0 {
			return FeeQuote{}, errors.New("wallet: amount + fee overflow")
		}
		var inputs []types.TxInput
		var collected uint64
		for _, c := range candidates {
			inputs = append(inputs, types.TxInput{
				PrevOut:   c.op,
				PubKey:    c.u.PubKey[:],
				Signature: dummySig[:],
			})
			sum, ov := bits.Add64(collected, c.u.Value, 0)
			if ov != 0 {
				return FeeQuote{}, errors.New("wallet: balance overflow")
			}
			collected = sum
			if collected >= needed {
				break
			}
		}
		if collected < needed {
			return FeeQuote{}, fmt.Errorf("%w: have %d, need %d", ErrInsufficientFunds, collected, needed)
		}

		outputs := make([]types.TxOutput, len(baseOutputs))
		copy(outputs, baseOutputs)
		if change := collected - needed; change > 0 {
			outputs = append(outputs, types.TxOutput{Value: change, RecipientPubKey: changePub[:]})
		}
		tx := types.Tx{
			Version:   types.CurrentSchemaVersion,
			NetworkID: w.networkID,
			Type:      txType,
			Inputs:    inputs,
			Outputs:   outputs,
			Payload:   payload,
		}
		txW := weight.TxWeight(&tx)
		minHi, minFee := bits.Mul64(minFeePerWeight, txW)
		feeHi, recFee := bits.Mul64(feePerWeight, txW)
		if minHi > 0 || feeHi > 0 {
			return FeeQuote{}, errors.New("wallet: fee calculation overflow")
		}
		if recFee < minFee {
			recFee = minFee
		}
		lastQuote = FeeQuote{
			Inputs:          len(inputs),
			Outputs:         len(outputs),
			Weight:          txW,
			MinFee:          minFee,
			Fee:             recFee,
			MinFeePerWeight: minFeePerWeight,
			FeePerWeight:    feePerWeight,
		}
		if estFee >= recFee {
			// Keep estFee when shrinking would re-introduce a change output and raise tx weight.
			if estFee > lastQuote.Fee {
				lastQuote.Fee = estFee
			}
			return lastQuote, nil
		}
		estFee = recFee
	}
	return FeeQuote{}, errors.New("wallet: fee estimation failed to converge")
}

func (w *Wallet) createTxOutputs(txType types.TxType, baseOutputs []types.TxOutput, fee uint64, payload []byte) (types.Tx, error) {
	var totalOut uint64
	for _, out := range baseOutputs {
		sum, carry := bits.Add64(totalOut, out.Value, 0)
		if carry != 0 {
			return types.Tx{}, errors.New("wallet: output sum overflow")
		}
		totalOut = sum
	}
	needed, carry := bits.Add64(totalOut, fee, 0)
	if carry != 0 {
		return types.Tx{}, errors.New("wallet: amount + fee overflow")
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	var inputs []types.TxInput
	var privs []*secp256k1.PrivateKey
	var collected uint64
	for _, c := range w.sortedNativeUTXOsLocked() {
		inputs = append(inputs, types.TxInput{
			PrevOut: c.op,
			PubKey:  c.u.PubKey[:],
		})
		privs = append(privs, c.priv)
		sum, ov := bits.Add64(collected, c.u.Value, 0)
		if ov != 0 {
			return types.Tx{}, errors.New("wallet: balance overflow")
		}
		collected = sum
		if collected >= needed {
			break
		}
	}
	if collected < needed {
		return types.Tx{}, fmt.Errorf("%w: have %d, need %d", ErrInsufficientFunds, collected, needed)
	}

	outputs := make([]types.TxOutput, len(baseOutputs))
	copy(outputs, baseOutputs)
	if change := collected - needed; change > 0 {
		changePub := w.pubOrder[0]
		outputs = append(outputs, types.TxOutput{Value: change, RecipientPubKey: changePub[:]})
	}

	tx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: w.networkID,
		Type:      txType,
		Inputs:    inputs,
		Outputs:   outputs,
		Payload:   payload,
	}
	for i := range tx.Inputs {
		sh, err := tx.SigHash(i)
		if err != nil {
			return types.Tx{}, err
		}
		sig, err := crypto.Sign(privs[i], sh)
		if err != nil {
			return types.Tx{}, err
		}
		tx.Inputs[i].Signature = sig[:]
	}

	txid := tx.TxID()
	w.txs[txid] = &TrackedTx{
		TxID:   txid,
		Status: TxStatusUnconfirmed,
	}
	return tx, nil
}
