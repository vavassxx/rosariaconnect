package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

func callRPC(t *testing.T, url, token, method string, params any) RPCResponse {
	t.Helper()
	var pBytes json.RawMessage
	if params != nil {
		pBytes, _ = json.Marshal(params)
	}
	body, _ := json.Marshal(RPCRequest{JSONRPC: "2.0", ID: 1, Method: method, Params: pBytes})
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("rpc %s: %v", method, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rpc %s status %d", method, resp.StatusCode)
	}
	var out RPCResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode rpc %s: %v", method, err)
	}
	return out
}

func TestCoreAPIRPCAuthAndWebSocket(t *testing.T) {
	_, pub, _ := crypto.GenerateKey()
	st, err := storage.OpenNetwork(filepath.Join(t.TempDir(), "api.db"), types.NetworkRegtest)
	if err != nil {
		t.Fatalf("OpenNetwork: %v", err)
	}
	defer st.Close()

	// Non-loopback without AuthToken must be rejected.
	if _, err := NewServer(Config{ListenAddr: "0.0.0.0:0", NetworkID: types.NetworkRegtest}, st, mempool.New(mempool.DefaultConfig()), nil); err == nil {
		t.Fatalf("expected error for non-loopback without AuthToken")
	}

	srv, err := NewServer(Config{
		ListenAddr: "127.0.0.1:0",
		AuthToken:  "dev-secret",
		NetworkID:  types.NetworkRegtest,
		AllowWrite: false,
	}, st, mempool.New(mempool.DefaultConfig()), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close(context.Background())

	baseURL := "http://" + srv.Addr() + "/v1/rpc"

	// Unauthorized request must fail with 401.
	req, _ := http.NewRequest(http.MethodPost, baseURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"GetNetworkInfo"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("unauth request: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", resp.StatusCode)
	}

	// Authorized GetNetworkInfo & EstimateFee.
	info := callRPC(t, baseURL, "dev-secret", "GetNetworkInfo", nil)
	if info.Error != nil {
		t.Fatalf("GetNetworkInfo error: %+v", info.Error)
	}
	fee := callRPC(t, baseURL, "dev-secret", "EstimateFee", map[string]any{"target_weight": 350})
	if fee.Error != nil {
		t.Fatalf("EstimateFee error: %+v", fee.Error)
	}

	// SubmitTransaction when AllowWrite=false must fail with permission error.
	sub := callRPC(t, baseURL, "dev-secret", "SubmitTransaction", map[string]any{"tx_hex": "00"})
	if sub.Error == nil || sub.Error.Code != -32001 {
		t.Fatalf("expected permission error -32001, got %+v", sub.Error)
	}

	// WebSocket SubscribeBlocks receives published block event.
	wsURL := "ws://" + srv.Addr() + "/v1/ws?topic=blocks"
	hdr := http.Header{"Authorization": []string{"Bearer dev-secret"}}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close()

	deadline := time.Now().Add(2 * time.Second)
	for srv.SubscriberCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	gen, _ := storage.DefaultGenesis(types.NetworkRegtest)
	_ = pub
	_ = ledger.RegtestBlockReward
	srv.PublishBlock(&gen)

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, msg, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	var ev Event
	if err := json.Unmarshal(msg, &ev); err != nil || ev.Type != "block" {
		t.Fatalf("unexpected ws event: %s (err=%v)", msg, err)
	}

	// Prometheus /metrics endpoint exports chain and PoW telemetry.
	mReq, _ := http.NewRequest(http.MethodGet, "http://"+srv.Addr()+"/metrics", nil)
	mReq.Header.Set("Authorization", "Bearer dev-secret")
	mResp, err := http.DefaultClient.Do(mReq)
	if err != nil {
		t.Fatalf("GET /metrics: %v", err)
	}
	defer mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics status=%d", mResp.StatusCode)
	}
	mBody, _ := io.ReadAll(mResp.Body)
	mText := string(mBody)
	for _, want := range []string{"rosaria_chain_height ", "rosaria_utxo_count ", "rosaria_pow_hashes_total ", "rosaria_pow_hash_duration_seconds_total "} {
		if !strings.Contains(mText, want) {
			t.Fatalf("/metrics missing %q in:\n%s", want, mText)
		}
	}
}
