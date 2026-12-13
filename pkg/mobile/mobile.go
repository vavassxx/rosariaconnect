// Package mobile exposes a gomobile-compatible pure-Go facade over RosariaConnect wallet
// for Android (ARM64) and iOS/macOS clients without cgo or background mining.
package mobile

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

// NewSeed generates a 256-bit seed with a 4-byte SHA-256 checksum encoded as hex.
func NewSeed() (string, error) {
	return wallet.NewSeed()
}

// CreateEncryptedWallet creates an Argon2id + AES-256-GCM encrypted wallet backup from seedHex.
func CreateEncryptedWallet(seedHex, passphrase string, networkID int64) ([]byte, error) {
	if networkID <= 0 {
		return nil, errors.New("mobile: invalid networkID")
	}
	w, err := wallet.New(seedHex, uint32(networkID))
	if err != nil {
		return nil, err
	}
	return w.ExportBackup(passphrase)
}

// PrimaryAddress decrypts backupJSON and returns the primary 33-byte compressed pubkey hex.
func PrimaryAddress(backupJSON []byte, passphrase string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	pub := w.PrimaryAddress()
	return hex.EncodeToString(pub[:]), nil
}

// SummaryJSON decrypts backupJSON and returns wallet metadata/network identity as JSON.
func SummaryJSON(backupJSON []byte, passphrase string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(w.Summary())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// SyncSummaryJSON opens the local chain SQLite DB, syncs wallet state, and returns updated Summary JSON.
func SyncSummaryJSON(backupJSON []byte, passphrase, chainDBPath string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	st, err := storage.OpenNetwork(chainDBPath, w.Summary().NetworkID)
	if err != nil {
		return "", err
	}
	defer st.Close()
	if err := w.Sync(st, nil); err != nil {
		return "", err
	}
	b, err := json.Marshal(w.Summary())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CreateTransferHex syncs with chainDBPath and builds a signed canonical TRANSFER transaction hex.
func CreateTransferHex(backupJSON []byte, passphrase, toPubHex string, amount, fee int64, chainDBPath string) (string, error) {
	if amount <= 0 || fee < 0 {
		return "", errors.New("mobile: invalid amount or fee")
	}
	toPub, err := crypto.ParsePubKeyHex(toPubHex)
	if err != nil {
		return "", err
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	st, err := storage.OpenNetwork(chainDBPath, w.Summary().NetworkID)
	if err != nil {
		return "", err
	}
	defer st.Close()
	if err := w.Sync(st, nil); err != nil {
		return "", err
	}
	tx, err := w.CreateTransfer(toPub, uint64(amount), uint64(fee))
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(tx.MarshalCanonical()), nil
}

// ValidateAddress checks whether pubHex is a valid 33-byte compressed secp256k1 public key.
func ValidateAddress(pubHex string) error {
	_, err := crypto.ParsePubKeyHex(pubHex)
	return err
}

// MineNextBlock explicitly mines a single block on chainDBPath for the wallet's primary address.
// Uses Argon2id for devnet (NetworkTestnet) and sha256d for regtest.
func MineNextBlock(backupJSON []byte, passphrase, chainDBPath string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	netID := w.Summary().NetworkID
	st, err := storage.OpenNetwork(chainDBPath, netID)
	if err != nil {
		return "", err
	}
	defer st.Close()

	powFn := pow.HashSHA256d
	if netID == types.NetworkTestnet {
		powFn = pow.HashArgon2id
	}

	tipH, tipHash := st.Tip()
	nextH := tipH + 1
	nextBits, prevTS, err := st.ExpectedNextBits()
	if err != nil {
		return "", err
	}
	ts := uint64(time.Now().Unix())
	if ts < prevTS {
		ts = prevTS
	}

	minerPub := w.PrimaryAddress()
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], nextH)
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: minerPub[:]}},
	}

	txs := []types.Tx{cb}
	txids := []types.Hash{cb.TxID()}
	blk := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    netID,
			Height:       nextH,
			PreviousHash: tipHash,
			MerkleRoot:   types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, txids),
			Timestamp:    ts,
			Bits:         nextBits,
		},
		Transactions: txs,
	}

	start := time.Now()
	pow.SolveWith(&blk.Header, powFn)
	elapsedMs := time.Since(start).Milliseconds()

	if err := st.ApplyBlock(&blk, ledger.RegtestBlockReward); err != nil {
		return "", err
	}
	if err := w.Sync(st, nil); err != nil {
		return "", err
	}

	blkHash := blk.Header.Hash()
	state := st.StateHash()
	res, err := json.Marshal(map[string]any{
		"height":     blk.Header.Height,
		"hash":       hex.EncodeToString(blkHash[:]),
		"nonce":      blk.Header.Nonce,
		"elapsed_ms": elapsedMs,
		"state_hash": hex.EncodeToString(state[:]),
		"balance":    w.Summary().Balance,
	})
	if err != nil {
		return "", err
	}
	return string(res), nil
}

// RemoteNetworkInfoJSON queries GetNetworkInfo on a remote Core API node.
func RemoteNetworkInfoJSON(endpoint, token string) (string, error) {
	info, err := rosaria.NewClient(endpoint, token).GetNetworkInfo(context.Background())
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(info)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// RemoteSubmitTx submits a signed canonical transaction hex to a remote Core API node.
func RemoteSubmitTx(endpoint, token, txHex string) (string, error) {
	return rosaria.NewClient(endpoint, token).SubmitTransaction(context.Background(), txHex)
}
