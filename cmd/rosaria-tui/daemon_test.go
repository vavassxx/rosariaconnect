package main

import (
	"path/filepath"
	"testing"
)

func TestDaemonLifecycleMineAndNotifications(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "test.sock")

	d, err := NewDaemon(dir, sock)
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Close()

	var st StatusView
	if err := CallDaemon(sock, "status", nil, &st); err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.HasWallet || st.Unlocked {
		t.Fatalf("expected empty locked state, got %+v", st)
	}

	var seed string
	if err := CallDaemon(sock, "gen_seed", nil, &seed); err != nil {
		t.Fatalf("gen_seed: %v", err)
	}
	if err := CallDaemon(sock, "create_wallet", map[string]any{
		"seed":   seed,
		"pass":   "secret123",
		"devnet": false, // regtest for fast unit test
	}, &st); err != nil {
		t.Fatalf("create_wallet: %v", err)
	}
	if err := CallDaemon(sock, "set_config", map[string]any{"rpc_url": ""}, &st); err != nil {
		t.Fatalf("clear rpc_url for local regtest: %v", err)
	}
	if !st.HasWallet || !st.Unlocked || st.Address == "" {
		t.Fatalf("expected unlocked wallet, got %+v", st)
	}

	var mineRes map[string]any
	if err := CallDaemon(sock, "mine_once", nil, &mineRes); err != nil {
		t.Fatalf("mine_once: %v", err)
	}
	if err := CallDaemon(sock, "status", nil, &st); err != nil {
		t.Fatalf("status after mine: %v", err)
	}
	if st.TipHeight != 1 || st.Balance == 0 || st.UnreadAlerts < 2 {
		t.Fatalf("unexpected post-mine status: %+v", st)
	}

	var alerts []Notification
	if err := CallDaemon(sock, "notifications", nil, &alerts); err != nil {
		t.Fatalf("notifications: %v", err)
	}
	if len(alerts) < 2 {
		t.Fatalf("expected >= 2 alerts, got %d", len(alerts))
	}

	if err := CallDaemon(sock, "notifications_read", nil, &st); err != nil {
		t.Fatalf("notifications_read: %v", err)
	}
	if st.UnreadAlerts != 0 {
		t.Fatalf("expected 0 unread alerts, got %d", st.UnreadAlerts)
	}

	// Verify exact fee estimation and auto-fee transfer via daemon.
	var quote struct {
		Inputs int    `json:"inputs"`
		Weight uint64 `json:"weight"`
		MinFee uint64 `json:"min_fee"`
		Fee    uint64 `json:"fee"`
	}
	if err := CallDaemon(sock, "estimate_fee", map[string]any{
		"kind":   "transfer",
		"to":     st.Address,
		"amount": 1_000_000_000_000,
	}, &quote); err != nil {
		t.Fatalf("estimate_fee: %v", err)
	}
	if quote.Inputs != 1 || quote.MinFee == 0 || quote.Fee < quote.MinFee {
		t.Fatalf("unexpected fee quote: %+v", quote)
	}

	var txRes map[string]string
	if err := CallDaemon(sock, "send_transfer", map[string]any{
		"to":        st.Address,
		"amount":    1_000_000_000_000,
		"fee":       0,
		"broadcast": false,
	}, &txRes); err != nil {
		t.Fatalf("send_transfer auto fee: %v", err)
	}
	if txRes["tx_hex"] == "" || txRes["fee"] == "" || txRes["fee"] == "0" {
		t.Fatalf("unexpected send_transfer result: %+v", txRes)
	}

	if err := CallDaemon(sock, "lock", nil, &st); err != nil {
		t.Fatalf("lock: %v", err)
	}
	if st.Unlocked {
		t.Fatalf("expected locked wallet")
	}
}

func TestParseAndFormatRsria(t *testing.T) {
	v, err := parseRsria("1.25")
	if err != nil {
		t.Fatalf("parseRsria: %v", err)
	}
	if v != 1_250_000_000_000 {
		t.Fatalf("got %d", v)
	}
	if got := formatRsria(v); got != "1.25 RSRIA" {
		t.Fatalf("formatRsria=%q", got)
	}
}

func TestDaemonBlocksDevnetOfflineMiningAndStaleFallback(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "devnet.sock")

	d, err := NewDaemon(dir, sock)
	if err != nil {
		t.Fatalf("NewDaemon: %v", err)
	}
	if err := d.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer d.Close()

	var seed string
	if err := CallDaemon(sock, "gen_seed", nil, &seed); err != nil {
		t.Fatalf("gen_seed: %v", err)
	}
	var st StatusView
	if err := CallDaemon(sock, "create_wallet", map[string]any{
		"seed":   seed,
		"pass":   "secret123",
		"devnet": true,
	}, &st); err != nil {
		t.Fatalf("create_wallet: %v", err)
	}
	if err := CallDaemon(sock, "mine_once", nil, nil); err == nil {
		t.Fatalf("expected devnet offline mine_once to fail")
	}
	if err := CallDaemon(sock, "set_auto_mine", map[string]bool{"enabled": true}, nil); err == nil {
		t.Fatalf("expected devnet offline set_auto_mine to fail")
	}
	if err := CallDaemon(sock, "set_config", map[string]any{"rpc_url": "http://127.0.0.1:1"}, &st); err != nil {
		t.Fatalf("set_config: %v", err)
	}
	if err := CallDaemon(sock, "sync", nil, &st); err == nil {
		t.Fatalf("expected sync with unreachable RPC to fail instead of falling back to stale local DB")
	}
}
