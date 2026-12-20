// Package ledger implements the in-memory UTXO set and consensus validation rules
// for COINBASE, TRANSFER, and BURN transactions and blocks.
package ledger

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"sort"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
)

// RegtestBlockReward is the placeholder block subsidy for regtest (50 RSRIA).
const RegtestBlockReward uint64 = 50 * types.Coin

const (
	maxCoinbaseDataLen = 100
	maxBurnPayloadLen  = 256
)

var (
	ErrUnsupportedTxType  = errors.New("ledger: unsupported transaction type")
	ErrNetworkMismatch    = errors.New("ledger: network_id mismatch")
	ErrVersionMismatch    = errors.New("ledger: schema version mismatch")
	ErrMissingUTXO        = errors.New("ledger: missing or already spent UTXO")
	ErrDuplicateInput     = errors.New("ledger: duplicate input outpoint")
	ErrInsufficientInputs = errors.New("ledger: outputs exceed inputs")
	ErrInvalidCoinbase    = errors.New("ledger: invalid coinbase transaction")
	ErrInvalidBlock       = errors.New("ledger: invalid block")
	ErrInvalidAmount      = errors.New("ledger: invalid or overflowing amount")
	ErrInvalidService     = errors.New("ledger: invalid service announcement or update")
	ErrLockTimeNotReached = errors.New("ledger: transaction lock_time not reached")
	ErrPayloadTooLarge    = errors.New("ledger: payload not allowed or exceeds limit")
	ErrWeightExceeded     = errors.New("ledger: transaction or block weight exceeds limit")
)

// ServiceRecord holds the on-chain state of a registered service.
type ServiceRecord struct {
	ServiceID     types.Hash
	OwnerPubKey   [crypto.PubKeySize]byte
	Name          string
	Version       string
	RepoURL       string
	ReleaseHash   []byte
	Summary       string
	Status        uint32
	CreatedHeight uint64
	UpdatedHeight uint64
}

// UTXOEntry represents an unspent transaction output.
type UTXOEntry struct {
	Value      uint64
	PubKey     [crypto.PubKeySize]byte
	Height     uint64
	IsCoinbase bool
	AssetID    types.Hash
}

// UTXOSet holds the active unspent transaction outputs, asset registry, and service registry in memory.
type UTXOSet struct {
	entries  map[types.OutPoint]UTXOEntry
	services map[types.Hash]ServiceRecord
	assets   map[types.Hash]AssetRecord
}

// NewUTXOSet creates an empty UTXOSet.
func NewUTXOSet() *UTXOSet {
	return &UTXOSet{
		entries:  make(map[types.OutPoint]UTXOEntry),
		services: make(map[types.Hash]ServiceRecord),
		assets:   make(map[types.Hash]AssetRecord),
	}
}

// Get returns the UTXOEntry for op if present.
func (u *UTXOSet) Get(op types.OutPoint) (UTXOEntry, bool) {
	e, ok := u.entries[op]
	return e, ok
}

// Len returns the number of unspent outputs in the set.
func (u *UTXOSet) Len() int {
	return len(u.entries)
}

// Insert adds or overwrites an entry in the UTXO set (used when restoring from storage).
func (u *UTXOSet) Insert(op types.OutPoint, entry UTXOEntry) {
	u.entries[op] = entry
}

// Remove deletes an entry from the UTXO set (used during block rollback on reorg).
func (u *UTXOSet) Remove(op types.OutPoint) {
	delete(u.entries, op)
}

// GetService returns a ServiceRecord if registered.
func (u *UTXOSet) GetService(id types.Hash) (ServiceRecord, bool) {
	r, ok := u.services[id]
	return r, ok
}

// InsertService sets a ServiceRecord in the state (used when restoring or rolling back).
func (u *UTXOSet) InsertService(rec ServiceRecord) {
	u.services[rec.ServiceID] = rec
}

// RemoveService deletes a ServiceRecord from the state (used during block rollback on reorg).
func (u *UTXOSet) RemoveService(id types.Hash) {
	delete(u.services, id)
}

// OwnedUTXO pairs an OutPoint with its UTXOEntry.
type OwnedUTXO struct {
	OutPoint types.OutPoint
	Entry    UTXOEntry
}

// ListForPubKey returns all UTXOs owned by pub, deterministically sorted by OutPoint.
func (u *UTXOSet) ListForPubKey(pub [crypto.PubKeySize]byte) []OwnedUTXO {
	var res []OwnedUTXO
	for op, e := range u.entries {
		if e.PubKey == pub {
			res = append(res, OwnedUTXO{OutPoint: op, Entry: e})
		}
	}
	sort.Slice(res, func(i, j int) bool {
		if cmp := bytes.Compare(res[i].OutPoint.TxID[:], res[j].OutPoint.TxID[:]); cmp != 0 {
			return cmp < 0
		}
		return res[i].OutPoint.Vout < res[j].OutPoint.Vout
	})
	return res
}

// Clone returns an independent copy of the UTXOSet.
func (u *UTXOSet) Clone() *UTXOSet {
	c := &UTXOSet{
		entries:  make(map[types.OutPoint]UTXOEntry, len(u.entries)),
		services: make(map[types.Hash]ServiceRecord, len(u.services)),
		assets:   make(map[types.Hash]AssetRecord, len(u.assets)),
	}
	for k, v := range u.entries {
		c.entries[k] = v
	}
	for k, v := range u.services {
		c.services[k] = v
	}
	for k, v := range u.assets {
		c.assets[k] = v
	}
	return c
}

// StateHash returns a deterministic digest of the entire UTXO set.
func (u *UTXOSet) StateHash(networkID, version uint32) types.Hash {
	ops := make([]types.OutPoint, 0, len(u.entries))
	for op := range u.entries {
		ops = append(ops, op)
	}
	sort.Slice(ops, func(i, j int) bool {
		if cmp := bytes.Compare(ops[i].TxID[:], ops[j].TxID[:]); cmp != 0 {
			return cmp < 0
		}
		return ops[i].Vout < ops[j].Vout
	})

	buf := make([]byte, 0, len(ops)*82)
	var tmp8 [8]byte
	var tmp4 [4]byte
	for _, op := range ops {
		e := u.entries[op]
		buf = append(buf, op.TxID[:]...)
		binary.LittleEndian.PutUint32(tmp4[:], op.Vout)
		buf = append(buf, tmp4[:]...)
		binary.LittleEndian.PutUint64(tmp8[:], e.Value)
		buf = append(buf, tmp8[:]...)
		buf = append(buf, e.PubKey[:]...)
		binary.LittleEndian.PutUint64(tmp8[:], e.Height)
		buf = append(buf, tmp8[:]...)
		if e.IsCoinbase {
			buf = append(buf, 1)
		} else {
			buf = append(buf, 0)
		}
		if e.AssetID != (types.Hash{}) {
			buf = append(buf, e.AssetID[:]...)
		}
	}

	sids := make([]types.Hash, 0, len(u.services))
	for id := range u.services {
		sids = append(sids, id)
	}
	sort.Slice(sids, func(i, j int) bool { return bytes.Compare(sids[i][:], sids[j][:]) < 0 })
	for _, id := range sids {
		r := u.services[id]
		buf = append(buf, r.ServiceID[:]...)
		buf = append(buf, r.OwnerPubKey[:]...)
		buf = append(buf, r.Name...)
		buf = append(buf, r.Version...)
		binary.LittleEndian.PutUint32(tmp4[:], r.Status)
		buf = append(buf, tmp4[:]...)
		binary.LittleEndian.PutUint64(tmp8[:], r.UpdatedHeight)
		buf = append(buf, tmp8[:]...)
	}

	aids := make([]types.Hash, 0, len(u.assets))
	for id := range u.assets {
		aids = append(aids, id)
	}
	sort.Slice(aids, func(i, j int) bool { return bytes.Compare(aids[i][:], aids[j][:]) < 0 })
	for _, id := range aids {
		a := u.assets[id]
		buf = append(buf, a.AssetID[:]...)
		buf = append(buf, a.CreatorPubKey[:]...)
		buf = append(buf, a.IssuerPubKey[:]...)
		binary.LittleEndian.PutUint64(tmp8[:], a.Supply)
		buf = append(buf, tmp8[:]...)
		binary.LittleEndian.PutUint64(tmp8[:], a.MaxSupply)
		buf = append(buf, tmp8[:]...)
		if a.AuthActive {
			buf = append(buf, 1)
		} else {
			buf = append(buf, 0)
		}
	}
	return crypto.TaggedHash(crypto.DomainTag(networkID, version, "utxostate"), buf)
}

func safeAdd(a, b uint64) (uint64, error) {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return 0, ErrInvalidAmount
	}
	return sum, nil
}

// ValidateTx validates a non-coinbase transaction against the current UTXO set
// without mutating it, returning the implied fee and burned amount.
func (u *UTXOSet) ValidateTx(tx *types.Tx, expectedNetworkID uint32) (fee uint64, burned uint64, err error) {
	return u.ValidateTxAtHeight(tx, expectedNetworkID, ^uint64(0))
}

// ValidateTxAtHeight validates a non-coinbase transaction at blockHeight (enforcing LockTime).
func (u *UTXOSet) ValidateTxAtHeight(tx *types.Tx, expectedNetworkID uint32, blockHeight uint64) (fee uint64, burned uint64, err error) {
	if tx.Version != types.CurrentSchemaVersion {
		return 0, 0, fmt.Errorf("%w: got %d, want %d", ErrVersionMismatch, tx.Version, types.CurrentSchemaVersion)
	}
	if tx.NetworkID != expectedNetworkID {
		return 0, 0, fmt.Errorf("%w: got %d, want %d", ErrNetworkMismatch, tx.NetworkID, expectedNetworkID)
	}
	if tx.LockTime > 0 && tx.LockTime > blockHeight {
		return 0, 0, fmt.Errorf("%w: lock_time %d > height %d", ErrLockTimeNotReached, tx.LockTime, blockHeight)
	}
	if weight.TxWeight(tx) > weight.MaxTxWeight {
		return 0, 0, fmt.Errorf("%w: tx weight %d > %d", ErrWeightExceeded, weight.TxWeight(tx), weight.MaxTxWeight)
	}
	if tx.Type != types.TxTypeTransfer && tx.Type != types.TxTypeBurn &&
		tx.Type != types.TxTypeServiceAnnouncement && tx.Type != types.TxTypeServiceUpdate &&
		!isAssetTxType(tx.Type) {
		return 0, 0, fmt.Errorf("%w: %d", ErrUnsupportedTxType, tx.Type)
	}
	if tx.Type == types.TxTypeTransfer && len(tx.Payload) > 0 {
		return 0, 0, fmt.Errorf("%w: TRANSFER must not carry payload", ErrPayloadTooLarge)
	}
	if tx.Type == types.TxTypeBurn && len(tx.Payload) > maxBurnPayloadLen {
		return 0, 0, fmt.Errorf("%w: BURN payload %d > %d", ErrPayloadTooLarge, len(tx.Payload), maxBurnPayloadLen)
	}
	if len(tx.Inputs) == 0 {
		return 0, 0, fmt.Errorf("%w: empty inputs", ErrInvalidAmount)
	}
	if (tx.Type == types.TxTypeTransfer || tx.Type == types.TxTypeBurn) && len(tx.Outputs) == 0 {
		return 0, 0, fmt.Errorf("%w: empty outputs", ErrInvalidAmount)
	}
	if tx.Type == types.TxTypeServiceAnnouncement || tx.Type == types.TxTypeServiceUpdate {
		if err := u.validateServicePayload(tx); err != nil {
			return 0, 0, err
		}
	}

	seen := make(map[types.OutPoint]struct{}, len(tx.Inputs))
	inByAsset := make(map[types.Hash]uint64, 2)
	for i, in := range tx.Inputs {
		if in.PrevOut.IsZero() {
			return 0, 0, fmt.Errorf("%w: zero outpoint at input %d", ErrMissingUTXO, i)
		}
		if _, dup := seen[in.PrevOut]; dup {
			return 0, 0, fmt.Errorf("%w: %x:%d", ErrDuplicateInput, in.PrevOut.TxID, in.PrevOut.Vout)
		}
		seen[in.PrevOut] = struct{}{}

		entry, ok := u.entries[in.PrevOut]
		if !ok {
			return 0, 0, fmt.Errorf("%w: %x:%d", ErrMissingUTXO, in.PrevOut.TxID, in.PrevOut.Vout)
		}
		if len(in.PubKey) != crypto.PubKeySize || !bytes.Equal(in.PubKey, entry.PubKey[:]) {
			return 0, 0, fmt.Errorf("ledger: input %d pubkey mismatch", i)
		}
		if len(in.Signature) != crypto.SignatureSize {
			return 0, 0, fmt.Errorf("ledger: input %d invalid signature length %d", i, len(in.Signature))
		}
		sigHash, err := tx.SigHash(i)
		if err != nil {
			return 0, 0, err
		}
		var sig [crypto.SignatureSize]byte
		copy(sig[:], in.Signature)
		if err := crypto.Verify(entry.PubKey, sigHash, sig); err != nil {
			return 0, 0, fmt.Errorf("ledger: input %d signature invalid: %w", i, err)
		}

		inByAsset[entry.AssetID], err = safeAdd(inByAsset[entry.AssetID], entry.Value)
		if err != nil {
			return 0, 0, err
		}
	}

	outByAsset := make(map[types.Hash]uint64, 2)
	burnedAssets := make(map[types.Hash]uint64)
	for i, out := range tx.Outputs {
		if out.Value == 0 {
			return 0, 0, fmt.Errorf("%w: output %d has zero value", ErrInvalidAmount, i)
		}
		if len(out.RecipientPubKey) == 0 {
			if out.AssetID == (types.Hash{}) {
				if tx.Type != types.TxTypeBurn {
					return 0, 0, fmt.Errorf("ledger: output %d has empty recipient in non-burn tx", i)
				}
				var err error
				burned, err = safeAdd(burned, out.Value)
				if err != nil {
					return 0, 0, err
				}
			} else {
				if tx.Type != types.TxTypeAssetBurn {
					return 0, 0, fmt.Errorf("ledger: output %d has empty asset recipient in non-asset-burn tx", i)
				}
				var err error
				burnedAssets[out.AssetID], err = safeAdd(burnedAssets[out.AssetID], out.Value)
				if err != nil {
					return 0, 0, err
				}
			}
		} else if err := crypto.ValidatePubKey(out.RecipientPubKey); err != nil {
			return 0, 0, fmt.Errorf("ledger: output %d invalid pubkey: %w", i, err)
		}

		var err error
		outByAsset[out.AssetID], err = safeAdd(outByAsset[out.AssetID], out.Value)
		if err != nil {
			return 0, 0, err
		}
	}

	if tx.Type == types.TxTypeBurn && burned == 0 {
		return 0, 0, fmt.Errorf("%w: burn tx must have at least one burn output", ErrInvalidAmount)
	}
	totalInRSRIA := inByAsset[types.Hash{}]
	totalOutRSRIA := outByAsset[types.Hash{}]
	if totalInRSRIA < totalOutRSRIA {
		return 0, 0, fmt.Errorf("%w: RSRIA inputs %d < outputs %d", ErrInsufficientInputs, totalInRSRIA, totalOutRSRIA)
	}
	fee = totalInRSRIA - totalOutRSRIA
	if err := u.validateAssetConservation(tx, fee, inByAsset, outByAsset, burnedAssets); err != nil {
		return 0, 0, err
	}
	return fee, burned, nil
}

func (u *UTXOSet) validateServicePayload(tx *types.Tx) error {
	switch tx.Type {
	case types.TxTypeServiceAnnouncement:
		var a types.ServiceAnnouncement
		if err := a.UnmarshalCanonical(tx.Payload); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidService, err)
		}
		if a.ServiceID == (types.Hash{}) {
			return fmt.Errorf("%w: zero service_id", ErrInvalidService)
		}
		if _, exists := u.services[a.ServiceID]; exists {
			return fmt.Errorf("%w: service_id already registered", ErrInvalidService)
		}
		if err := crypto.ValidatePubKey(a.OwnerPubKey); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidService, err)
		}
		if len(a.Name) == 0 || len(a.Name) > 64 || len(a.Version) == 0 || len(a.Version) > 32 ||
			len(a.RepoURL) > 256 || len(a.Summary) > 256 || (len(a.ReleaseHash) != 0 && len(a.ReleaseHash) != 32) {
			return fmt.Errorf("%w: field length constraint violated", ErrInvalidService)
		}
		if len(a.OwnerSignature) != crypto.SignatureSize {
			return fmt.Errorf("%w: invalid owner signature length", ErrInvalidService)
		}
		var pk [crypto.PubKeySize]byte
		copy(pk[:], a.OwnerPubKey)
		var sig [crypto.SignatureSize]byte
		copy(sig[:], a.OwnerSignature)
		if err := crypto.Verify(pk, a.SigningHash(tx.NetworkID, tx.Version), sig); err != nil {
			return fmt.Errorf("%w: owner signature verification failed: %v", ErrInvalidService, err)
		}
		return nil

	case types.TxTypeServiceUpdate:
		var upd types.ServiceUpdate
		if err := upd.UnmarshalCanonical(tx.Payload); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidService, err)
		}
		rec, exists := u.services[upd.ServiceID]
		if !exists {
			return fmt.Errorf("%w: unknown service_id", ErrInvalidService)
		}
		if len(upd.Version) == 0 || len(upd.Version) > 32 || len(upd.RepoURL) > 256 ||
			len(upd.Summary) > 256 || (len(upd.ReleaseHash) != 0 && len(upd.ReleaseHash) != 32) {
			return fmt.Errorf("%w: field length constraint violated", ErrInvalidService)
		}
		if upd.Status != types.ServiceStatusActive && upd.Status != types.ServiceStatusDeprecated {
			return fmt.Errorf("%w: invalid status %d", ErrInvalidService, upd.Status)
		}
		if len(upd.OwnerSignature) != crypto.SignatureSize {
			return fmt.Errorf("%w: invalid owner signature length", ErrInvalidService)
		}
		var sig [crypto.SignatureSize]byte
		copy(sig[:], upd.OwnerSignature)
		if err := crypto.Verify(rec.OwnerPubKey, upd.SigningHash(tx.NetworkID, tx.Version), sig); err != nil {
			return fmt.Errorf("%w: owner signature verification failed: %v", ErrInvalidService, err)
		}
		return nil
	}
	return nil
}

func (u *UTXOSet) applyTx(tx *types.Tx, height uint64, isCoinbase bool) {
	txid := tx.TxID()
	if !isCoinbase {
		for _, in := range tx.Inputs {
			delete(u.entries, in.PrevOut)
		}
	}
	for vout, out := range tx.Outputs {
		if len(out.RecipientPubKey) == 0 {
			// Burn outputs are provably unspendable and never enter the UTXO set.
			continue
		}
		var pk [crypto.PubKeySize]byte
		copy(pk[:], out.RecipientPubKey)
		u.entries[types.OutPoint{TxID: txid, Vout: uint32(vout)}] = UTXOEntry{
			Value:      out.Value,
			PubKey:     pk,
			Height:     height,
			IsCoinbase: isCoinbase,
			AssetID:    out.AssetID,
		}
	}
	if isAssetTxType(tx.Type) {
		u.applyAssetTx(tx, height)
	}
	switch tx.Type {
	case types.TxTypeServiceAnnouncement:
		var a types.ServiceAnnouncement
		if err := a.UnmarshalCanonical(tx.Payload); err == nil {
			var pk [crypto.PubKeySize]byte
			copy(pk[:], a.OwnerPubKey)
			u.services[a.ServiceID] = ServiceRecord{
				ServiceID:     a.ServiceID,
				OwnerPubKey:   pk,
				Name:          a.Name,
				Version:       a.Version,
				RepoURL:       a.RepoURL,
				ReleaseHash:   append([]byte(nil), a.ReleaseHash...),
				Summary:       a.Summary,
				Status:        types.ServiceStatusActive,
				CreatedHeight: height,
				UpdatedHeight: height,
			}
		}
	case types.TxTypeServiceUpdate:
		var upd types.ServiceUpdate
		if err := upd.UnmarshalCanonical(tx.Payload); err == nil {
			if rec, ok := u.services[upd.ServiceID]; ok {
				rec.Version = upd.Version
				rec.RepoURL = upd.RepoURL
				rec.ReleaseHash = append([]byte(nil), upd.ReleaseHash...)
				rec.Summary = upd.Summary
				rec.Status = upd.Status
				rec.UpdatedHeight = height
				u.services[upd.ServiceID] = rec
			}
		}
	}
}

func validateCoinbase(cb *types.Tx, expectedNetworkID uint32, height uint64, maxReward uint64) error {
	if cb.Version != types.CurrentSchemaVersion {
		return fmt.Errorf("%w: coinbase version %d", ErrVersionMismatch, cb.Version)
	}
	if cb.NetworkID != expectedNetworkID {
		return fmt.Errorf("%w: coinbase network %d", ErrNetworkMismatch, cb.NetworkID)
	}
	if cb.Type != types.TxTypeCoinbase {
		return fmt.Errorf("%w: first tx must be coinbase", ErrInvalidCoinbase)
	}
	if len(cb.Payload) != 0 {
		return fmt.Errorf("%w: coinbase must not carry payload", ErrPayloadTooLarge)
	}
	if len(cb.Inputs) != 1 || !cb.Inputs[0].PrevOut.IsZero() || len(cb.Inputs[0].PubKey) != 0 {
		return fmt.Errorf("%w: malformed coinbase input", ErrInvalidCoinbase)
	}
	if len(cb.Inputs[0].Signature) > maxCoinbaseDataLen {
		return fmt.Errorf("%w: coinbase data too long", ErrInvalidCoinbase)
	}
	// BIP-34 style height commitment prevents duplicate coinbase TxIDs across blocks.
	if height > 0 {
		if len(cb.Inputs[0].Signature) < 8 || binary.LittleEndian.Uint64(cb.Inputs[0].Signature[:8]) != height {
			return fmt.Errorf("%w: coinbase must commit to block height %d", ErrInvalidCoinbase, height)
		}
	}
	if len(cb.Outputs) == 0 {
		return fmt.Errorf("%w: coinbase has no outputs", ErrInvalidCoinbase)
	}

	var totalOut uint64
	for i, out := range cb.Outputs {
		if out.Value == 0 {
			return fmt.Errorf("%w: coinbase output %d is zero", ErrInvalidAmount, i)
		}
		if out.AssetID != (types.Hash{}) {
			return fmt.Errorf("%w: coinbase output %d must be native RSRIA", ErrInvalidCoinbase, i)
		}
		if err := crypto.ValidatePubKey(out.RecipientPubKey); err != nil {
			return fmt.Errorf("%w: coinbase output %d: %v", ErrInvalidCoinbase, i, err)
		}
		var err error
		totalOut, err = safeAdd(totalOut, out.Value)
		if err != nil {
			return err
		}
	}
	if totalOut > maxReward {
		return fmt.Errorf("%w: coinbase outputs %d exceed reward+fees %d", ErrInvalidCoinbase, totalOut, maxReward)
	}
	return nil
}

// ApplyBlock validates all transactions in blk and atomically updates u on success.
func (u *UTXOSet) ApplyBlock(blk *types.Block, expectedNetworkID uint32, blockReward uint64) error {
	if blk.Header.Version != types.CurrentSchemaVersion {
		return fmt.Errorf("%w: block version %d", ErrVersionMismatch, blk.Header.Version)
	}
	if blk.Header.NetworkID != expectedNetworkID {
		return fmt.Errorf("%w: block network %d", ErrNetworkMismatch, blk.Header.NetworkID)
	}
	if len(blk.Transactions) == 0 {
		return fmt.Errorf("%w: empty block", ErrInvalidBlock)
	}
	if w := weight.BlockWeight(blk); w > weight.MaxBlockWeightCeiling {
		return fmt.Errorf("%w: block weight %d > %d", ErrWeightExceeded, w, weight.MaxBlockWeightCeiling)
	}

	txids := make([]types.Hash, len(blk.Transactions))
	seenTx := make(map[types.Hash]struct{}, len(blk.Transactions))
	for i := range blk.Transactions {
		id := blk.Transactions[i].TxID()
		if _, dup := seenTx[id]; dup {
			return fmt.Errorf("%w: duplicate txid %x", ErrInvalidBlock, id)
		}
		seenTx[id] = struct{}{}
		txids[i] = id
	}
	wantMerkle := types.ComputeMerkleRoot(blk.Header.NetworkID, blk.Header.Version, txids)
	if blk.Header.MerkleRoot != wantMerkle {
		return fmt.Errorf("%w: merkle root mismatch", ErrInvalidBlock)
	}

	staged := u.Clone()
	var totalFees uint64
	for i := 1; i < len(blk.Transactions); i++ {
		tx := &blk.Transactions[i]
		fee, _, err := staged.ValidateTxAtHeight(tx, expectedNetworkID, blk.Header.Height)
		if err != nil {
			return fmt.Errorf("tx %d: %w", i, err)
		}
		totalFees, err = safeAdd(totalFees, fee)
		if err != nil {
			return err
		}
		staged.applyTx(tx, blk.Header.Height, false)
	}

	maxReward, err := safeAdd(blockReward, totalFees)
	if err != nil {
		return err
	}
	cb := &blk.Transactions[0]
	if err := validateCoinbase(cb, expectedNetworkID, blk.Header.Height, maxReward); err != nil {
		return err
	}
	// BIP-30 guard: coinbase TxID must not overwrite an existing unspent output.
	cbID := cb.TxID()
	for vout := range cb.Outputs {
		if _, dup := staged.entries[types.OutPoint{TxID: cbID, Vout: uint32(vout)}]; dup {
			return fmt.Errorf("%w: duplicate coinbase outpoint", ErrInvalidCoinbase)
		}
	}
	staged.applyTx(cb, blk.Header.Height, true)

	u.entries = staged.entries
	u.services = staged.services
	u.assets = staged.assets
	return nil
}

// ApplyTxAtHeight validates and applies a single non-coinbase transaction to u in place,
// returning its fee. Intended for staged candidate block assembly on a cloned UTXOSet.
func (u *UTXOSet) ApplyTxAtHeight(tx *types.Tx, expectedNetworkID uint32, height uint64) (uint64, error) {
	fee, _, err := u.ValidateTxAtHeight(tx, expectedNetworkID, height)
	if err != nil {
		return 0, err
	}
	u.applyTx(tx, height, false)
	return fee, nil
}
