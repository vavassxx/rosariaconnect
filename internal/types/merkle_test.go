package types

import (
	"crypto/sha256"
	"testing"
)

func TestMerkleProofAllSizesAndTamper(t *testing.T) {
	for _, n := range []int{1, 2, 3, 5, 8} {
		txids := make([]Hash, n)
		for i := range txids {
			txids[i] = sha256.Sum256([]byte{byte(i + 1)})
		}
		root := ComputeMerkleRoot(NetworkRegtest, CurrentSchemaVersion, txids)
		for idx := range txids {
			proof, err := BuildMerkleProof(NetworkRegtest, CurrentSchemaVersion, txids, idx)
			if err != nil {
				t.Fatalf("n=%d idx=%d BuildMerkleProof: %v", n, idx, err)
			}
			if !VerifyMerkleProof(NetworkRegtest, CurrentSchemaVersion, root, proof) {
				t.Fatalf("n=%d idx=%d VerifyMerkleProof failed", n, idx)
			}
			// Mutated TxID must fail verification.
			bad := proof
			bad.TxID[0] ^= 0xff
			if VerifyMerkleProof(NetworkRegtest, CurrentSchemaVersion, root, bad) {
				t.Fatalf("n=%d idx=%d expected failure on tampered TxID", n, idx)
			}
		}
	}
}
