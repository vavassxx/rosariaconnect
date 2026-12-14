// Package types defines the core RosariaConnect consensus data structures
// and their canonical serialization and hashing primitives.
package types

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

// ErrInvalidTxIndex is returned when building a Merkle proof for an out-of-range index.
var ErrInvalidTxIndex = errors.New("types: transaction index out of range")

const (
	// CurrentSchemaVersion is the active consensus wire schema version.
	CurrentSchemaVersion uint32 = 1

	// Network identifiers for domain separation.
	NetworkMainnet uint32 = 1
	NetworkTestnet uint32 = 2
	NetworkRegtest uint32 = 3

	// Coin is 1 RSRIA in base units (12 decimal places).
	Coin uint64 = 1_000_000_000_000
)

// TxType identifies the transaction kind defined in the MVP specification.
type TxType uint32

const (
	TxTypeUnspecified         TxType = 0
	TxTypeCoinbase            TxType = 1
	TxTypeTransfer            TxType = 2
	TxTypeBurn                TxType = 3
	TxTypeServiceAnnouncement TxType = 4
	TxTypeServiceUpdate       TxType = 5
	TxTypeAssetCreate         TxType = 6
	TxTypeAssetMint           TxType = 7
	TxTypeAssetBurn           TxType = 8
	TxTypeAssetAuthTransfer   TxType = 9
	TxTypeAssetAuthRevoke     TxType = 10
)

// Hash is a 32-byte SHA-256 digest.
type Hash [32]byte

// OutPoint references a specific output of a prior transaction.
type OutPoint struct {
	TxID Hash
	Vout uint32
}

// IsZero reports whether the OutPoint is the all-zero null outpoint.
func (o OutPoint) IsZero() bool {
	return o.TxID == (Hash{}) && o.Vout == 0
}

// TxInput spends an existing OutPoint (or carries coinbase metadata when Type == TxTypeCoinbase).
type TxInput struct {
	PrevOut   OutPoint
	PubKey    []byte
	Signature []byte
}

// TxOutput creates a new UTXO (or an unspendable BURN output when RecipientPubKey is empty).
// AssetID == Hash{} (all zeros) represents native RSRIA.
type TxOutput struct {
	Value           uint64
	RecipientPubKey []byte
	AssetID         Hash
}

// Tx represents a RosariaConnect transaction.
type Tx struct {
	Version   uint32
	NetworkID uint32
	Type      TxType
	Inputs    []TxInput
	Outputs   []TxOutput
	Payload   []byte
	LockTime  uint64
}

// BlockHeader contains the consensus header fields of a block.
type BlockHeader struct {
	Version      uint32
	NetworkID    uint32
	Height       uint64
	PreviousHash Hash
	MerkleRoot   Hash
	Timestamp    uint64
	Bits         uint32
	Nonce        uint64
	PowAux       []byte
}

// Block pairs a BlockHeader with its ordered list of transactions.
type Block struct {
	Header       BlockHeader
	Transactions []Tx
}

// TxID computes the domain-separated canonical transaction identifier.
func (tx *Tx) TxID() Hash {
	return crypto.TaggedHash(
		crypto.DomainTag(tx.NetworkID, tx.Version, "txid"),
		tx.MarshalCanonical(),
	)
}

// SigHash computes the domain-separated signing digest for inputIdx.
func (tx *Tx) SigHash(inputIdx int) (Hash, error) {
	if inputIdx < 0 || inputIdx >= len(tx.Inputs) {
		return Hash{}, fmt.Errorf("types: input index %d out of range [0,%d)", inputIdx, len(tx.Inputs))
	}
	var idxBuf [4]byte
	binary.LittleEndian.PutUint32(idxBuf[:], uint32(inputIdx))
	return crypto.TaggedHash(
		crypto.DomainTag(tx.NetworkID, tx.Version, "sighash"),
		tx.MarshalSigning(),
		idxBuf[:],
	), nil
}

// Hash computes the domain-separated canonical block header hash.
func (h *BlockHeader) Hash() Hash {
	return crypto.TaggedHash(
		crypto.DomainTag(h.NetworkID, h.Version, "blockhash"),
		h.MarshalCanonical(),
	)
}

// ComputeMerkleRoot computes the binary Merkle root over txids with domain separation.
func ComputeMerkleRoot(networkID, version uint32, txids []Hash) Hash {
	if len(txids) == 0 {
		return Hash{}
	}
	tag := crypto.DomainTag(networkID, version, "merkle")
	level := make([]Hash, len(txids))
	copy(level, txids)
	for len(level) > 1 {
		if len(level)%2 == 1 {
			level = append(level, level[len(level)-1])
		}
		next := make([]Hash, len(level)/2)
		for i := 0; i < len(level); i += 2 {
			next[i/2] = crypto.TaggedHash(tag, level[i][:], level[i+1][:])
		}
		level = next
	}
	return level[0]
}
