package types

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/codec"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

type testVectors struct {
	TxCanonicalHex          string `json:"tx_canonical_hex"`
	TxIDHex                 string `json:"txid_hex"`
	SigHash0Hex             string `json:"sighash0_hex"`
	BlockHeaderCanonicalHex string `json:"block_header_canonical_hex"`
	BlockHashHex            string `json:"block_hash_hex"`
	MerkleRootHex           string `json:"merkle_root_hex"`
}

func sampleTxAndHeader() (Tx, BlockHeader) {
	var prevHash [32]byte
	var pubkey [crypto.PubKeySize]byte
	var sig [32]byte
	for i := range prevHash {
		prevHash[i] = byte(i + 1)
		sig[i] = byte(0x50 + i)
	}
	pubkey[0] = 0x02
	for i := 1; i < len(pubkey); i++ {
		pubkey[i] = byte(0xa0 + i)
	}
	var sig64 [crypto.SignatureSize]byte
	copy(sig64[:32], sig[:])
	copy(sig64[32:], sig[:])

	tx := Tx{
		Version:   CurrentSchemaVersion,
		NetworkID: NetworkRegtest,
		Type:      TxTypeTransfer,
		Inputs: []TxInput{
			{
				PrevOut:   OutPoint{TxID: prevHash, Vout: 1},
				PubKey:    pubkey[:],
				Signature: sig64[:],
			},
		},
		Outputs: []TxOutput{
			{
				Value:           5 * Coin,
				RecipientPubKey: pubkey[:],
			},
		},
	}

	txid := tx.TxID()
	merkle := ComputeMerkleRoot(NetworkRegtest, CurrentSchemaVersion, []Hash{txid, prevHash})

	hdr := BlockHeader{
		Version:      CurrentSchemaVersion,
		NetworkID:    NetworkRegtest,
		Height:       1,
		PreviousHash: prevHash,
		MerkleRoot:   merkle,
		Timestamp:    1765650000,
		Bits:         0x207fffff,
		Nonce:        42,
	}
	return tx, hdr
}

func TestBlockRoundTripAndVectors(t *testing.T) {
	tx, hdr := sampleTxAndHeader()
	blk := Block{
		Header:       hdr,
		Transactions: []Tx{tx},
	}

	raw := blk.MarshalCanonical()
	var decoded Block
	if err := decoded.UnmarshalCanonical(raw); err != nil {
		t.Fatalf("UnmarshalCanonical(Block): %v", err)
	}
	if !bytes.Equal(raw, decoded.MarshalCanonical()) {
		t.Fatalf("Block re-encode mismatch")
	}

	// Verify committed test vectors in testdata/s1_vectors.json.
	vecBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "s1_vectors.json"))
	if err != nil {
		t.Fatalf("read test vectors: %v", err)
	}
	var vec testVectors
	if err := json.Unmarshal(vecBytes, &vec); err != nil {
		t.Fatalf("parse test vectors: %v", err)
	}

	txRaw := tx.MarshalCanonical()
	if got := hex.EncodeToString(txRaw); got != vec.TxCanonicalHex {
		t.Errorf("tx_canonical_hex mismatch:\ngot:  %s\nwant: %s", got, vec.TxCanonicalHex)
	}
	txid := tx.TxID()
	if got := hex.EncodeToString(txid[:]); got != vec.TxIDHex {
		t.Errorf("txid_hex mismatch:\ngot:  %s\nwant: %s", got, vec.TxIDHex)
	}
	sh, err := tx.SigHash(0)
	if err != nil {
		t.Fatalf("SigHash: %v", err)
	}
	if got := hex.EncodeToString(sh[:]); got != vec.SigHash0Hex {
		t.Errorf("sighash0_hex mismatch:\ngot:  %s\nwant: %s", got, vec.SigHash0Hex)
	}

	hdrRaw := hdr.MarshalCanonical()
	if got := hex.EncodeToString(hdrRaw); got != vec.BlockHeaderCanonicalHex {
		t.Errorf("block_header_canonical_hex mismatch:\ngot:  %s\nwant: %s", got, vec.BlockHeaderCanonicalHex)
	}
	bh := hdr.Hash()
	if got := hex.EncodeToString(bh[:]); got != vec.BlockHashHex {
		t.Errorf("block_hash_hex mismatch:\ngot:  %s\nwant: %s", got, vec.BlockHashHex)
	}
	if got := hex.EncodeToString(hdr.MerkleRoot[:]); got != vec.MerkleRootHex {
		t.Errorf("merkle_root_hex mismatch:\ngot:  %s\nwant: %s", got, vec.MerkleRootHex)
	}
}

func TestTxSigHashAndNetworkIsolation(t *testing.T) {
	priv, pub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	tx := Tx{
		Version:   CurrentSchemaVersion,
		NetworkID: NetworkRegtest,
		Type:      TxTypeTransfer,
		Inputs: []TxInput{
			{
				PrevOut: OutPoint{TxID: Hash{1}, Vout: 0},
				PubKey:  pub[:],
			},
		},
		Outputs: []TxOutput{
			{Value: 100, RecipientPubKey: pub[:]},
		},
	}
	sh, err := tx.SigHash(0)
	if err != nil {
		t.Fatalf("SigHash: %v", err)
	}
	sig, err := crypto.Sign(priv, sh)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	tx.Inputs[0].Signature = sig[:]
	if err := crypto.Verify(pub, sh, sig); err != nil {
		t.Fatalf("Verify on regtest: %v", err)
	}

	// Same tx moved to mainnet must produce a different SigHash.
	txMain := tx
	txMain.NetworkID = NetworkMainnet
	shMain, err := txMain.SigHash(0)
	if err != nil {
		t.Fatalf("SigHash mainnet: %v", err)
	}
	if err := crypto.Verify(pub, shMain, sig); !errors.Is(err, crypto.ErrInvalidSignature) {
		t.Fatalf("expected signature invalid across networks, got %v", err)
	}
}

func TestRejectNonCanonicalTx(t *testing.T) {
	// Unknown field 99 in Tx.
	unknownField := []byte{0x98, 0x06, 0x01} // field 99, varint 1
	var tx Tx
	if err := tx.UnmarshalCanonical(unknownField); !errors.Is(err, codec.ErrInvalidWire) {
		t.Fatalf("expected ErrInvalidWire for unknown field, got %v", err)
	}

	// Explicitly encoded default version = 0 (field 1, varint 0).
	explicitZero := []byte{0x08, 0x00}
	if err := tx.UnmarshalCanonical(explicitZero); !errors.Is(err, codec.ErrNonCanonical) {
		t.Fatalf("expected ErrNonCanonical for explicit default field, got %v", err)
	}
}
