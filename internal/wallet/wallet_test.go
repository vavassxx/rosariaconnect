package wallet

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

func makeWalletCB(netID uint32, height uint64, pub [crypto.PubKeySize]byte, val uint64) types.Tx {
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

func makeWalletBlk(netID uint32, height uint64, prev types.Hash, txs []types.Tx) types.Block {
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

func TestSeedDerivationBackupAndRestore(t *testing.T) {
	seed, err := NewSeed()
	if err != nil {
		t.Fatalf("NewSeed: %v", err)
	}
	// Corrupted checksum must fail.
	badSeed := "ff" + seed[2:]
	if _, err := DecodeSeed(badSeed); !errors.Is(err, ErrInvalidSeed) {
		t.Fatalf("expected ErrInvalidSeed for bad checksum, got %v", err)
	}

	wReg, err := New(seed, types.NetworkRegtest)
	if err != nil {
		t.Fatalf("New regtest wallet: %v", err)
	}
	wMain, err := New(seed, types.NetworkMainnet)
	if err != nil {
		t.Fatalf("New mainnet wallet: %v", err)
	}
	if wReg.PrimaryAddress() == wMain.PrimaryAddress() {
		t.Fatalf("expected network isolation in key derivation")
	}

	backup, err := wReg.ExportBackup("correct horse battery staple")
	if err != nil {
		t.Fatalf("ExportBackup: %v", err)
	}
	if _, err := RestoreBackup(backup, "wrong passphrase"); !errors.Is(err, ErrInvalidPassphrase) {
		t.Fatalf("expected ErrInvalidPassphrase, got %v", err)
	}
	restored, err := RestoreBackup(backup, "correct horse battery staple")
	if err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}
	if restored.PrimaryAddress() != wReg.PrimaryAddress() {
		t.Fatalf("restored primary address mismatch")
	}
}

func TestWalletSyncTxStatusesReorgAndSniffing(t *testing.T) {
	seed, _ := NewSeed()
	w, err := New(seed, types.NetworkRegtest)
	if err != nil {
		t.Fatalf("New wallet: %v", err)
	}
	alicePub := w.PrimaryAddress()

	_, bobPub, _ := crypto.GenerateKey()
	ownerPriv, ownerPub, _ := crypto.GenerateKey()

	cb0 := makeWalletCB(types.NetworkRegtest, 0, alicePub, ledger.RegtestBlockReward)
	genesis := makeWalletBlk(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})

	st, err := storage.Open(filepath.Join(t.TempDir(), "chain.db"), types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()

	pool := mempool.New(mempool.DefaultConfig())
	if err := w.Sync(st, pool); err != nil {
		t.Fatalf("initial Sync: %v", err)
	}

	sum := w.Summary()
	if sum.Ticker != "RSRIA" || sum.Balance != ledger.RegtestBlockReward || sum.Sniffing {
		t.Fatalf("unexpected initial summary: %+v", sum)
	}

	// Create transfer -> unconfirmed in pool.
	tx1, err := w.CreateTransfer(bobPub, 10*types.Coin, 1*types.Coin)
	if err != nil {
		t.Fatalf("CreateTransfer: %v", err)
	}
	if err := pool.Add(&tx1, st); err != nil {
		t.Fatalf("pool.Add: %v", err)
	}
	if err := w.Sync(st, pool); err != nil {
		t.Fatalf("Sync unconfirmed: %v", err)
	}
	st1, ok := w.GetTxStatus(tx1.TxID())
	if !ok || st1.Status != TxStatusUnconfirmed || st1.Confirmations != 0 {
		t.Fatalf("expected unconfirmed status, got %+v", st1)
	}

	// Include tx1 + a service announcement in block A1.
	ann := types.ServiceAnnouncement{
		ServiceID:   types.Hash(sha256.Sum256([]byte("svc-wallet-test"))),
		OwnerPubKey: ownerPub[:],
		Name:        "TestSvc",
		Version:     "1.0.0",
	}
	annSig, _ := crypto.Sign(ownerPriv, ann.SigningHash(types.NetworkRegtest, types.CurrentSchemaVersion))
	ann.OwnerSignature = annSig[:]

	txAnn := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeServiceAnnouncement,
		Inputs:    []types.TxInput{{PrevOut: types.OutPoint{TxID: tx1.TxID(), Vout: 1}, PubKey: alicePub[:]}},
		Outputs:   []types.TxOutput{{Value: 38 * types.Coin, RecipientPubKey: alicePub[:]}},
		Payload:   ann.MarshalCanonical(),
	}
	// Sign txAnn using wallet's key via restored copy or separate test; here just check tx1 confirmation first.
	_ = txAnn

	cbA1 := makeWalletCB(types.NetworkRegtest, 1, bobPub, ledger.RegtestBlockReward+1*types.Coin)
	blkA1 := makeWalletBlk(types.NetworkRegtest, 1, genesis.Header.Hash(), []types.Tx{cbA1, tx1})
	if err := st.ApplyBlock(&blkA1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock A1: %v", err)
	}
	pool.RemoveConfirmed(blkA1.Transactions)

	if err := w.Sync(st, pool); err != nil {
		t.Fatalf("Sync A1: %v", err)
	}
	st1, _ = w.GetTxStatus(tx1.TxID())
	if st1.Status != TxStatusConfirmed || st1.Confirmations != 1 {
		t.Fatalf("expected confirmed:1, got %+v", st1)
	}

	// Build competing heavier branch B1 -> B2 (without tx1) to trigger reorg.
	cbB1 := makeWalletCB(types.NetworkRegtest, 1, bobPub, ledger.RegtestBlockReward)
	blkB1 := makeWalletBlk(types.NetworkRegtest, 1, genesis.Header.Hash(), []types.Tx{cbB1})
	if err := st.ApplyBlock(&blkB1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock B1: %v", err)
	}
	cbB2 := makeWalletCB(types.NetworkRegtest, 2, bobPub, ledger.RegtestBlockReward)
	blkB2 := makeWalletBlk(types.NetworkRegtest, 2, blkB1.Header.Hash(), []types.Tx{cbB2})
	if err := st.ApplyBlock(&blkB2, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock B2: %v", err)
	}

	if err := w.Sync(st, pool); err != nil {
		t.Fatalf("Sync after reorg: %v", err)
	}
	st1, _ = w.GetTxStatus(tx1.TxID())
	if st1.Status != TxStatusReorged || st1.Confirmations != 0 {
		t.Fatalf("expected TxStatusReorged after reorg, got %+v", st1)
	}

	// Sniffing disabled by default: service announcement is ignored until explicitly enabled.
	if len(w.SniffedServices()) != 0 {
		t.Fatalf("expected 0 sniffed services when disabled")
	}
	w.SetSniffing(true)
	// Test scanning a block with a service announcement directly via scanBlockLocked on a fresh block.
	b3Tx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeServiceAnnouncement,
		Inputs:    []types.TxInput{{PrevOut: types.OutPoint{TxID: cb0.TxID(), Vout: 0}, PubKey: alicePub[:]}},
		Outputs:   []types.TxOutput{{Value: 49 * types.Coin, RecipientPubKey: alicePub[:]}},
		Payload:   ann.MarshalCanonical(),
	}
	sh3, _ := b3Tx.SigHash(0)
	sig3, _ := crypto.Sign(w.keys[alicePub], sh3)
	b3Tx.Inputs[0].Signature = sig3[:]

	cbB3 := makeWalletCB(types.NetworkRegtest, 3, bobPub, ledger.RegtestBlockReward+1*types.Coin)
	blkB3 := makeWalletBlk(types.NetworkRegtest, 3, blkB2.Header.Hash(), []types.Tx{cbB3, b3Tx})
	if err := st.ApplyBlock(&blkB3, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock B3: %v", err)
	}
	if err := w.Sync(st, pool); err != nil {
		t.Fatalf("Sync B3 with sniffing: %v", err)
	}
	if got := w.SniffedServices(); len(got) != 1 || got[0].Name != "TestSvc" {
		t.Fatalf("expected 1 sniffed service TestSvc, got %+v", got)
	}
}

func TestAutoFeeMatchesMempoolMinAcrossMultiUTXOAndBurn(t *testing.T) {
	seed, _ := NewSeed()
	w, err := New(seed, types.NetworkRegtest)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	alicePub := w.PrimaryAddress()
	_, bobPub, _ := crypto.GenerateKey()

	// Create 6 blocks so Alice has 6 distinct coinbase UTXOs (forces multi-input tx > 500 weight).
	cb0 := makeWalletCB(types.NetworkRegtest, 0, alicePub, ledger.RegtestBlockReward)
	genesis := makeWalletBlk(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})
	st, err := storage.Open(filepath.Join(t.TempDir(), "chain.db"), types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()

	prev := genesis.Header.Hash()
	for h := uint64(1); h <= 5; h++ {
		cb := makeWalletCB(types.NetworkRegtest, h, alicePub, ledger.RegtestBlockReward)
		blk := makeWalletBlk(types.NetworkRegtest, h, prev, []types.Tx{cb})
		if err := st.ApplyBlock(&blk, ledger.RegtestBlockReward); err != nil {
			t.Fatalf("ApplyBlock %d: %v", h, err)
		}
		prev = blk.Header.Hash()
	}

	pool := mempool.New(mempool.DefaultConfig())
	if err := w.Sync(st, pool); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if sum := w.Summary(); sum.UTXOCount != 6 {
		t.Fatalf("expected 6 UTXOs, got %d", sum.UTXOCount)
	}

	// Send 210 RSRIA: requires 5 UTXOs -> weight well over 1000.
	tx, quote, err := w.CreateTransferAuto(bobPub, 210*types.Coin, 0, 0)
	if err != nil {
		t.Fatalf("CreateTransferAuto: %v", err)
	}
	if quote.Inputs != 5 || quote.Fee < quote.MinFee || quote.Fee != MinFeeForTx(&tx, 0) {
		t.Fatalf("unexpected multi-input quote: %+v, minForTx=%d", quote, MinFeeForTx(&tx, 0))
	}
	if err := pool.Add(&tx, st); err != nil {
		t.Fatalf("mempool rejected auto-fee multi-input transfer: %v (quote=%+v)", err, quote)
	}

	// Test BURN with long memo using auto fee.
	burnPool := mempool.New(mempool.DefaultConfig())
	longMemo := string(make([]byte, 200))
	burnTx, burnQuote, err := w.CreateBurnAuto(10*types.Coin, longMemo, 1500, 1000)
	if err != nil {
		t.Fatalf("CreateBurnAuto: %v", err)
	}
	if burnQuote.Fee < burnQuote.MinFee || burnQuote.FeePerWeight != 1500 {
		t.Fatalf("unexpected burn quote: %+v", burnQuote)
	}
	if err := burnPool.Add(&burnTx, st); err != nil {
		t.Fatalf("mempool rejected auto-fee burn: %v (quote=%+v)", err, burnQuote)
	}
}
