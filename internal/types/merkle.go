package types

import "github.com/vavassxx/rosariaconnect/internal/crypto"

// MerkleProof proves inclusion of TxID in a block's MerkleRoot without full block bodies.
type MerkleProof struct {
	TxID       Hash   `json:"txid"`
	Siblings   []Hash `json:"siblings"`
	SiblingOnL []bool `json:"sibling_on_left"`
}

// BuildMerkleProof constructs a Merkle inclusion proof for txids[txIdx].
func BuildMerkleProof(networkID, version uint32, txids []Hash, txIdx int) (MerkleProof, error) {
	if txIdx < 0 || txIdx >= len(txids) {
		return MerkleProof{}, ErrInvalidTxIndex
	}
	tag := crypto.DomainTag(networkID, version, "merkle")
	level := make([]Hash, len(txids))
	copy(level, txids)

	idx := txIdx
	var siblings []Hash
	var onLeft []bool
	for len(level) > 1 {
		if len(level)%2 == 1 {
			level = append(level, level[len(level)-1])
		}
		if idx%2 == 0 {
			siblings = append(siblings, level[idx+1])
			onLeft = append(onLeft, false)
		} else {
			siblings = append(siblings, level[idx-1])
			onLeft = append(onLeft, true)
		}

		next := make([]Hash, len(level)/2)
		for i := 0; i < len(level); i += 2 {
			next[i/2] = crypto.TaggedHash(tag, level[i][:], level[i+1][:])
		}
		level = next
		idx /= 2
	}
	return MerkleProof{
		TxID:       txids[txIdx],
		Siblings:   siblings,
		SiblingOnL: onLeft,
	}, nil
}

// VerifyMerkleProof verifies that proof.TxID hashes up to expectedRoot.
func VerifyMerkleProof(networkID, version uint32, expectedRoot Hash, proof MerkleProof) bool {
	if len(proof.Siblings) != len(proof.SiblingOnL) {
		return false
	}
	tag := crypto.DomainTag(networkID, version, "merkle")
	cur := proof.TxID
	for i := range proof.Siblings {
		if proof.SiblingOnL[i] {
			cur = crypto.TaggedHash(tag, proof.Siblings[i][:], cur[:])
		} else {
			cur = crypto.TaggedHash(tag, cur[:], proof.Siblings[i][:])
		}
	}
	return cur == expectedRoot
}
