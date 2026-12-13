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
)

// RegtestBlockReward is the placeholder block subsidy for regtest (50 RSRIA).
const RegtestBlockReward uint64 = 50 * types.Coin

const maxCoinbaseDataLen = 100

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
)

// UTXOEntry represents an unspent transaction output.
type UTXOEntry struct {
	Value      uint64
	PubKey     [crypto.PubKeySize]byte
	Height     uint64
	IsCoinbase bool
}

// UTXOSet holds the active unspent transaction outputs in memory.
type UTXOSet struct {
	entries map[types.OutPoint]UTXOEntry
}

// NewUTXOSet creates an empty UTXOSet.
func NewUTXOSet() *UTXOSet {
	return &UTXOSet{
		entries: make(map[types.OutPoint]UTXOEntry),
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
		entries: make(map[types.OutPoint]UTXOEntry, len(u.entries)),
	}
	for k, v := range u.entries {
		c.entries[k] = v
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
	if tx.Version != types.CurrentSchemaVersion {
		return 0, 0, fmt.Errorf("%w: got %d, want %d", ErrVersionMismatch, tx.Version, types.CurrentSchemaVersion)
	}
	if tx.NetworkID != expectedNetworkID {
		return 0, 0, fmt.Errorf("%w: got %d, want %d", ErrNetworkMismatch, tx.NetworkID, expectedNetworkID)
	}
	if tx.Type != types.TxTypeTransfer && tx.Type != types.TxTypeBurn {
		return 0, 0, fmt.Errorf("%w: %d", ErrUnsupportedTxType, tx.Type)
	}
	if len(tx.Inputs) == 0 || len(tx.Outputs) == 0 {
		return 0, 0, fmt.Errorf("%w: empty inputs or outputs", ErrInvalidAmount)
	}

	seen := make(map[types.OutPoint]struct{}, len(tx.Inputs))
	var totalIn uint64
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

		totalIn, err = safeAdd(totalIn, entry.Value)
		if err != nil {
			return 0, 0, err
		}
	}

	var totalOut uint64
	for i, out := range tx.Outputs {
		if out.Value == 0 {
			return 0, 0, fmt.Errorf("%w: output %d has zero value", ErrInvalidAmount, i)
		}
		if len(out.RecipientPubKey) == 0 {
			if tx.Type != types.TxTypeBurn {
				return 0, 0, fmt.Errorf("ledger: output %d has empty recipient in non-burn tx", i)
			}
			burned, err = safeAdd(burned, out.Value)
			if err != nil {
				return 0, 0, err
			}
		} else if err := crypto.ValidatePubKey(out.RecipientPubKey); err != nil {
			return 0, 0, fmt.Errorf("ledger: output %d invalid pubkey: %w", i, err)
		}

		totalOut, err = safeAdd(totalOut, out.Value)
		if err != nil {
			return 0, 0, err
		}
	}

	if tx.Type == types.TxTypeBurn && burned == 0 {
		return 0, 0, fmt.Errorf("%w: burn tx must have at least one burn output", ErrInvalidAmount)
	}
	if totalIn < totalOut {
		return 0, 0, fmt.Errorf("%w: inputs %d < outputs %d", ErrInsufficientInputs, totalIn, totalOut)
	}
	return totalIn - totalOut, burned, nil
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
		}
	}
}

func validateCoinbase(cb *types.Tx, expectedNetworkID uint32, maxReward uint64) error {
	if cb.Version != types.CurrentSchemaVersion {
		return fmt.Errorf("%w: coinbase version %d", ErrVersionMismatch, cb.Version)
	}
	if cb.NetworkID != expectedNetworkID {
		return fmt.Errorf("%w: coinbase network %d", ErrNetworkMismatch, cb.NetworkID)
	}
	if cb.Type != types.TxTypeCoinbase {
		return fmt.Errorf("%w: first tx must be coinbase", ErrInvalidCoinbase)
	}
	if len(cb.Inputs) != 1 || !cb.Inputs[0].PrevOut.IsZero() || len(cb.Inputs[0].PubKey) != 0 {
		return fmt.Errorf("%w: malformed coinbase input", ErrInvalidCoinbase)
	}
	if len(cb.Inputs[0].Signature) > maxCoinbaseDataLen {
		return fmt.Errorf("%w: coinbase data too long", ErrInvalidCoinbase)
	}
	if len(cb.Outputs) == 0 {
		return fmt.Errorf("%w: coinbase has no outputs", ErrInvalidCoinbase)
	}

	var totalOut uint64
	for i, out := range cb.Outputs {
		if out.Value == 0 {
			return fmt.Errorf("%w: coinbase output %d is zero", ErrInvalidAmount, i)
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
		fee, _, err := staged.ValidateTx(tx, expectedNetworkID)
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
	if err := validateCoinbase(cb, expectedNetworkID, maxReward); err != nil {
		return err
	}
	staged.applyTx(cb, blk.Header.Height, true)

	u.entries = staged.entries
	return nil
}
