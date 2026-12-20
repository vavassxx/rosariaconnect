package main

import (
	"context"
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

func TestNodeTUIConfigAndControllerLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node-tui.json")

	seed, err := wallet.NewSeed()
	if err != nil {
		t.Fatalf("NewSeed: %v", err)
	}
	w, err := wallet.New(seed, types.NetworkRegtest)
	if err != nil {
		t.Fatalf("wallet.New: %v", err)
	}
	pub := w.PrimaryAddress()
	_, bobPub, _ := crypto.GenerateKey()

	cfg := defaultNodeTUIConfig()
	cfg.Devnet = false
	cfg.LANMode = false
	cfg.DBPath = filepath.Join(dir, "chain.db")
	cfg.ListenAddr = "/ip4/127.0.0.1/tcp/0"
	cfg.RPCAddr = "127.0.0.1:0"
	cfg.MinerPub = hex.EncodeToString(pub[:])

	if err := saveNodeTUIConfig(cfgPath, cfg); err != nil {
		t.Fatalf("saveNodeTUIConfig: %v", err)
	}
	loaded := loadNodeTUIConfig(cfgPath)
	if loaded.DBPath != cfg.DBPath || loaded.MinerPub != cfg.MinerPub {
		t.Fatalf("config roundtrip mismatch: %+v", loaded)
	}

	ctrl := &nodeController{}
	if err := ctrl.Start(loaded); err != nil {
		t.Fatalf("ctrl.Start: %v", err)
	}
	defer ctrl.Stop()

	snap := ctrl.Snapshot()
	if !snap.Running || snap.RPCAddr == "" {
		t.Fatalf("expected running node with bound RPC, got %+v", snap)
	}

	h, _, err := ctrl.MineOne()
	if err != nil || h != 1 {
		t.Fatalf("MineOne: h=%d err=%v", h, err)
	}

	// Sync wallet via RPC, build auto-fee transfer, submit to mempool, and verify MineOne confirms it.
	rpcURL := "http://" + snap.RPCAddr
	ctx := context.Background()
	if err := w.SyncFromRPC(ctx, rpcURL, ""); err != nil {
		t.Fatalf("SyncFromRPC: %v", err)
	}
	rate, minRate := wallet.FetchFeeRate(ctx, rpcURL, "")
	tx, _, err := w.CreateTransferAuto(bobPub, 5*types.Coin, rate, minRate)
	if err != nil {
		t.Fatalf("CreateTransferAuto: %v", err)
	}
	txid, err := rosaria.NewClient(rpcURL, "").SubmitTransaction(ctx, hex.EncodeToString(tx.MarshalCanonical()))
	if err != nil {
		t.Fatalf("SubmitTransaction: %v", err)
	}
	if ctrl.Snapshot().Metrics.MempoolSize != 1 {
		t.Fatalf("expected mempool size 1, got %d", ctrl.Snapshot().Metrics.MempoolSize)
	}

	h2, _, err := ctrl.MineOne()
	if err != nil || h2 != 2 {
		t.Fatalf("MineOne block 2: h=%d err=%v", h2, err)
	}
	if ctrl.Snapshot().Metrics.MempoolSize != 0 {
		t.Fatalf("expected mempool drained after MineOne, got %d", ctrl.Snapshot().Metrics.MempoolSize)
	}
	if _, err := rosaria.NewClient(rpcURL, "").GetTxProof(ctx, txid); err != nil {
		t.Fatalf("GetTxProof after MineOne: %v", err)
	}

	ctrl.Stop()
	if ctrl.Snapshot().Running {
		t.Fatalf("expected stopped node")
	}
}
