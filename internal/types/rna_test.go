package types

import (
	"bytes"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

func TestRNACanonicalPayloadsAndAssetID(t *testing.T) {
	_, pub1, _ := crypto.GenerateKey()
	_, pub2, _ := crypto.GenerateKey()

	id1 := ComputeAssetID(NetworkTestnet, CurrentSchemaVersion, pub1[:], 1)
	id2 := ComputeAssetID(NetworkTestnet, CurrentSchemaVersion, pub1[:], 2)
	if id1 == (Hash{}) || id1 == id2 {
		t.Fatalf("unexpected AssetIDs: %x %x", id1, id2)
	}

	cp := AssetCreatePayload{
		Nonce:         1,
		Name:          "Rosaria Dollar",
		Symbol:        "RUSD",
		Decimals:      6,
		InitialSupply: 1_000_000,
		MaxSupply:     10_000_000,
		CreatorPubKey: pub1[:],
	}
	raw := cp.MarshalCanonical()
	var cpDec AssetCreatePayload
	if err := cpDec.UnmarshalCanonical(raw); err != nil {
		t.Fatalf("AssetCreatePayload UnmarshalCanonical: %v", err)
	}
	if !bytes.Equal(cpDec.MarshalCanonical(), raw) {
		t.Fatalf("AssetCreatePayload non-canonical roundtrip")
	}

	mp := AssetMintPayload{AssetID: id1, Amount: 5000}
	var mpDec AssetMintPayload
	if err := mpDec.UnmarshalCanonical(mp.MarshalCanonical()); err != nil {
		t.Fatalf("AssetMintPayload UnmarshalCanonical: %v", err)
	}

	ap := AssetAuthTransferPayload{AssetID: id1, NewIssuerPubKey: pub2[:]}
	var apDec AssetAuthTransferPayload
	if err := apDec.UnmarshalCanonical(ap.MarshalCanonical()); err != nil {
		t.Fatalf("AssetAuthTransferPayload UnmarshalCanonical: %v", err)
	}

	rp := AssetAuthRevokePayload{AssetID: id1}
	var rpDec AssetAuthRevokePayload
	if err := rpDec.UnmarshalCanonical(rp.MarshalCanonical()); err != nil {
		t.Fatalf("AssetAuthRevokePayload UnmarshalCanonical: %v", err)
	}

	// Non-zero AssetID on TxOutput round-trips canonically; zero AssetID omits field 3.
	outZero := TxOutput{Value: 100, RecipientPubKey: pub1[:]}
	outAsset := TxOutput{Value: 200, RecipientPubKey: pub1[:], AssetID: id1}
	if len(outAsset.MarshalCanonical()) <= len(outZero.MarshalCanonical()) {
		t.Fatalf("expected non-zero AssetID to be encoded")
	}
	var outDec TxOutput
	if err := outDec.UnmarshalCanonical(outAsset.MarshalCanonical()); err != nil || outDec.AssetID != id1 {
		t.Fatalf("TxOutput with AssetID roundtrip failed: err=%v asset=%x", err, outDec.AssetID)
	}
}
