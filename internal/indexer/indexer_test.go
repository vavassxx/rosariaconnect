package indexer

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"path/filepath"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

func makeCB(netID uint32, height uint64, pub [crypto.PubKeySize]byte, val uint64) types.Tx {
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], height)
	return types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   []types.TxOutput{{Value: val, RecipientPubKey: pub[:]}},
	}
}

func makeBlk(netID uint32, height uint64, prev types.Hash, txs []types.Tx) types.Block {
	txids := make([]types.Hash, len(txs))
	for i := range txs {
		txids[i] = txs[i].TxID()
	}
	b := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    netID,
			Height:       height,
			PreviousHash: prev,
			MerkleRoot:   types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, txids),
			Timestamp:    1765650000 + height*60,
			Bits:         pow.RegtestBits,
		},
		Transactions: txs,
	}
	pow.Solve(&b.Header)
	return b
}

func signInput(t *testing.T, tx *types.Tx, priv *secp256k1.PrivateKey) {
	t.Helper()
	sh, err := tx.SigHash(0)
	if err != nil {
		t.Fatalf("SigHash: %v", err)
	}
	sig, err := crypto.Sign(priv, sh)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	tx.Inputs[0].Signature = sig[:]
}

func TestServiceAnnouncementUpdateValidationAndIndexerRebuild(t *testing.T) {
	payerPriv, payerPub, _ := crypto.GenerateKey()
	ownerPriv, ownerPub, _ := crypto.GenerateKey()
	otherPriv, _, _ := crypto.GenerateKey()

	tmp := t.TempDir()
	cb0 := makeCB(types.NetworkRegtest, 0, payerPub, ledger.RegtestBlockReward)
	genesis := makeBlk(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})

	st, err := storage.Open(filepath.Join(tmp, "core.db"), types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()

	serviceID := types.Hash(sha256.Sum256([]byte("rosaria-messenger-v1")))
	relHash := sha256.Sum256([]byte("release-0.1.0"))

	ann := types.ServiceAnnouncement{
		ServiceID:   serviceID,
		OwnerPubKey: ownerPub[:],
		Name:        "RosariaMessenger",
		Version:     "0.1.0",
		RepoURL:     "https://github.com/vavassxx/rosariaconnect",
		ReleaseHash: relHash[:],
		Summary:     "Decentralized E2EE messenger",
	}
	annSig, err := crypto.Sign(ownerPriv, ann.SigningHash(types.NetworkRegtest, types.CurrentSchemaVersion))
	if err != nil {
		t.Fatalf("sign announcement: %v", err)
	}
	ann.OwnerSignature = annSig[:]

	txAnn := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeServiceAnnouncement,
		Inputs:    []types.TxInput{{PrevOut: types.OutPoint{TxID: cb0.TxID(), Vout: 0}, PubKey: payerPub[:]}},
		Outputs:   []types.TxOutput{{Value: 49 * types.Coin, RecipientPubKey: payerPub[:]}},
		Payload:   ann.MarshalCanonical(),
	}
	signInput(t, &txAnn, payerPriv)

	cb1 := makeCB(types.NetworkRegtest, 1, payerPub, ledger.RegtestBlockReward+1*types.Coin)
	b1 := makeBlk(types.NetworkRegtest, 1, genesis.Header.Hash(), []types.Tx{cb1, txAnn})
	if err := st.ApplyBlock(&b1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock b1 (announcement): %v", err)
	}

	// Update signed by wrong key must fail validation!
	updBad := types.ServiceUpdate{
		ServiceID: serviceID,
		Version:   "0.2.0",
		Summary:   "Hijacked",
		Status:    types.ServiceStatusActive,
	}
	badSig, _ := crypto.Sign(otherPriv, updBad.SigningHash(types.NetworkRegtest, types.CurrentSchemaVersion))
	updBad.OwnerSignature = badSig[:]

	txUpdBad := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeServiceUpdate,
		Inputs:    []types.TxInput{{PrevOut: types.OutPoint{TxID: txAnn.TxID(), Vout: 0}, PubKey: payerPub[:]}},
		Outputs:   []types.TxOutput{{Value: 48 * types.Coin, RecipientPubKey: payerPub[:]}},
		Payload:   updBad.MarshalCanonical(),
	}
	signInput(t, &txUpdBad, payerPriv)
	if _, _, err := st.ValidateTx(&txUpdBad); !errors.Is(err, ledger.ErrInvalidService) {
		t.Fatalf("expected ErrInvalidService for wrong owner key, got %v", err)
	}

	// Valid update signed by original Service Owner Key.
	updOK := updBad
	updOK.Summary = "Added group chats"
	okSig, _ := crypto.Sign(ownerPriv, updOK.SigningHash(types.NetworkRegtest, types.CurrentSchemaVersion))
	updOK.OwnerSignature = okSig[:]

	txUpdOK := txUpdBad
	txUpdOK.Payload = updOK.MarshalCanonical()
	signInput(t, &txUpdOK, payerPriv)

	cb2 := makeCB(types.NetworkRegtest, 2, payerPub, ledger.RegtestBlockReward+1*types.Coin)
	b2 := makeBlk(types.NetworkRegtest, 2, b1.Header.Hash(), []types.Tx{cb2, txUpdOK})
	if err := st.ApplyBlock(&b2, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock b2 (update): %v", err)
	}

	// Independent indexer #1 syncs from Core BlockSource.
	idx1, err := Open(filepath.Join(tmp, "idx1.db"))
	if err != nil {
		t.Fatalf("indexer Open: %v", err)
	}
	defer idx1.Close()

	if err := idx1.Sync(st); err != nil {
		t.Fatalf("idx1.Sync: %v", err)
	}
	svc, err := idx1.GetService(serviceID)
	if err != nil {
		t.Fatalf("idx1.GetService: %v", err)
	}
	if svc.Version != "0.2.0" || svc.Summary != "Added group chats" || svc.CreatedHeight != 1 || svc.UpdatedHeight != 2 {
		t.Fatalf("unexpected indexed service: %+v", svc)
	}

	// Replace with a brand-new independent indexer #2 and verify identical view.
	idx2, err := Open(filepath.Join(tmp, "idx2.db"))
	if err != nil {
		t.Fatalf("idx2 Open: %v", err)
	}
	defer idx2.Close()
	if err := idx2.Sync(st); err != nil {
		t.Fatalf("idx2.Sync: %v", err)
	}
	found, err := idx2.SearchByName("messenger")
	if err != nil || len(found) != 1 || found[0].Version != "0.2.0" {
		t.Fatalf("idx2.SearchByName failed: len=%d err=%v", len(found), err)
	}
}
