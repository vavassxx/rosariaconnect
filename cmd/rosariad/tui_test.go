package main

import (
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

func TestNodeTUIConfigAndControllerLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node-tui.json")

	_, pub, _ := crypto.GenerateKey()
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
	ctrl.Stop()
	if ctrl.Snapshot().Running {
		t.Fatalf("expected stopped node")
	}
}
