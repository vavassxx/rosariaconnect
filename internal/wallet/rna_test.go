package wallet

import (
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

func TestWalletRNACreateBalanceAndTransfer(t *testing.T) {
	if ledger.AssetCreateMinRegFee != 15_000*types.Coin {
		t.Fatalf("expected AssetCreateMinRegFee=15000 RSRIA, got %d", ledger.AssetCreateMinRegFee)
	}

	seed, _ := NewSeed()
	w, err := New(seed, types.NetworkRegtest)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	alicePub := w.PrimaryAddress()
	_, bobPub, _ := crypto.GenerateKey()

	genReward := uint64(20_000) * types.Coin
	cb0 := makeWalletCB(types.NetworkRegtest, 0, alicePub, genReward)
	genesis := makeWalletBlk(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})
	st, err := storage.Open(filepath.Join(t.TempDir(), "rna-wallet.db"), types.NetworkRegtest, genesis, genReward)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()

	pool := mempool.New(mempool.DefaultConfig())
	if err := w.Sync(st, pool); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	// Create RNA token with auto fee (15,000 RSRIA reg fee + exact weight fee).
	createTx, assetID, quote, err := w.CreateAsset("Rosaria Gold", "RGLD", 6, 1_000_000_000, 10_000_000_000, 7, 0, 0, 0)
	if err != nil {
		t.Fatalf("CreateAsset: %v", err)
	}
	if quote.Fee < ledger.AssetCreateMinRegFee {
		t.Fatalf("expected fee >= 15000 RSRIA, got %d", quote.Fee)
	}
	if err := pool.Add(&createTx, st); err != nil {
		t.Fatalf("mempool.Add createTx: %v", err)
	}
	cb1 := makeWalletCB(types.NetworkRegtest, 1, alicePub, ledger.RegtestBlockReward+quote.Fee)
	blk1 := makeWalletBlk(types.NetworkRegtest, 1, genesis.Header.Hash(), []types.Tx{cb1, createTx})
	if err := st.ApplyBlock(&blk1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock 1: %v", err)
	}

	if err := w.Sync(st, nil); err != nil {
		t.Fatalf("Sync after create: %v", err)
	}
	if got := w.AssetBalance(assetID); got != 1_000_000_000 {
		t.Fatalf("AssetBalance = %d, want 1000000000", got)
	}
	if s := FormatAssetAmount(gotUnits(1_250_000), 6); s != "1.25" {
		t.Fatalf("FormatAssetAmount = %q", s)
	}
	if parsed, err := ParseAssetAmount("1.25", 6); err != nil || parsed != 1_250_000 {
		t.Fatalf("ParseAssetAmount = %d, err=%v", parsed, err)
	}

	// Transfer 250 RGLD (250_000_000 base units) to Bob with auto RSRIA fee.
	pool2 := mempool.New(mempool.DefaultConfig())
	xferTx, xQuote, err := w.CreateAssetTransfer(assetID, bobPub, 250_000_000, 0, 0, 0)
	if err != nil {
		t.Fatalf("CreateAssetTransfer: %v", err)
	}
	if err := pool2.Add(&xferTx, st); err != nil {
		t.Fatalf("mempool.Add xferTx: %v (quote=%+v)", err, xQuote)
	}
	cb2 := makeWalletCB(types.NetworkRegtest, 2, alicePub, ledger.RegtestBlockReward+xQuote.Fee)
	blk2 := makeWalletBlk(types.NetworkRegtest, 2, blk1.Header.Hash(), []types.Tx{cb2, xferTx})
	if err := st.ApplyBlock(&blk2, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock 2: %v", err)
	}

	if err := w.Sync(st, nil); err != nil {
		t.Fatalf("Sync after xfer: %v", err)
	}
	if got := w.AssetBalance(assetID); got != 750_000_000 {
		t.Fatalf("remaining AssetBalance = %d, want 750000000", got)
	}
}

func gotUnits(v uint64) uint64 { return v }
