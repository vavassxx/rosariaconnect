package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/uri"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
)

func newMockCoreRPC(t *testing.T) *httptest.Server {
	t.Helper()
	seen := make(map[string]bool)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "SubmitTransaction":
			var p struct {
				TxHex string `json:"tx_hex"`
			}
			_ = json.Unmarshal(req.Params, &p)
			raw, err := hex.DecodeString(p.TxHex)
			if err != nil {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -1, "message": "bad hex"}})
				return
			}
			var tx types.Tx
			if err := tx.UnmarshalCanonical(raw); err != nil {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -1, "message": "bad tx"}})
				return
			}
			id := tx.TxID()
			idHex := hex.EncodeToString(id[:])
			if seen[idHex] {
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32002, "message": "mempool: transaction already in pool"}})
				return
			}
			seen[idHex] = true
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]string{"txid": idHex}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "error": map[string]any{"code": -32601, "message": "not found"}})
		}
	}))
}

func makePaymentTxHex(t *testing.T, toPubHex string, value uint64) (string, string) {
	t.Helper()
	pub, err := crypto.ParsePubKeyHex(toPubHex)
	if err != nil {
		t.Fatalf("ParsePubKeyHex: %v", err)
	}
	tx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkTestnet,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: types.OutPoint{Vout: 0}}},
		Outputs:   []types.TxOutput{{Value: value, RecipientPubKey: pub[:]}},
	}
	raw := tx.MarshalCanonical()
	id := tx.TxID()
	return hex.EncodeToString(id[:]), hex.EncodeToString(raw)
}

func TestDemoWallAutoCallbackLoginAndSlots5x5(t *testing.T) {
	mockRPC := newMockCoreRPC(t)
	defer mockRPC.Close()

	srv, err := newWallServer(mockRPC.URL, "secret-node-token", types.NetworkTestnet, "")
	if err != nil {
		t.Fatalf("newWallServer: %v", err)
	}
	h := srv.routes()

	// 0. Ensure /api/status never leaks the backend RPC Bearer token.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if strings.Contains(rec.Body.String(), "secret-node-token") {
		t.Fatalf("/api/status leaked backend rpc token")
	}

	// 1. Request connect/auth challenge and validate both rosaria://connect and rosaria://sign URIs.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/challenge", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("challenge status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "secret-node-token") {
		t.Fatalf("/api/auth/challenge leaked backend rpc token")
	}
	var chResp struct {
		SID        string `json:"sid"`
		Challenge  string `json:"challenge"`
		ConnectURI string `json:"connect_uri"`
		SignURI    string `json:"sign_uri"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &chResp); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}
	parsedConn, err := uri.Parse(chResp.ConnectURI)
	if err != nil || parsedConn.Action != uri.ActionConnect || parsedConn.Challenge != chResp.Challenge || parsedConn.Callback == "" {
		t.Fatalf("invalid connect_uri %q (err=%v)", chResp.ConnectURI, err)
	}
	parsedSign, err := uri.Parse(chResp.SignURI)
	if err != nil || parsedSign.Action != uri.ActionSign || parsedSign.Challenge != chResp.Challenge {
		t.Fatalf("invalid sign_uri %q (err=%v)", chResp.SignURI, err)
	}

	// 2. Sign challenge with real wallet and deliver via automatic HTTP callback.
	seed, _ := wallet.NewSeed()
	w, err := wallet.New(seed, types.NetworkTestnet)
	if err != nil {
		t.Fatalf("wallet.New: %v", err)
	}
	pubHex, sigHex, err := w.SignAuthChallenge(chResp.Challenge)
	if err != nil {
		t.Fatalf("SignAuthChallenge: %v", err)
	}
	cbBody, _ := json.Marshal(map[string]string{
		"challenge": chResp.Challenge,
		"pubkey":    pubHex,
		"signature": sigHex,
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/callback?sid="+chResp.SID, bytes.NewReader(cbBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("callback status = %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Poll returns completed session automatically (zero copy-paste).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/auth/poll?sid="+chResp.SID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("poll status = %d", rec.Code)
	}
	var pollResp struct {
		Done         bool   `json:"done"`
		SessionToken string `json:"session_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pollResp); err != nil || !pollResp.Done || pollResp.SessionToken == "" {
		t.Fatalf("unexpected poll response: %s", rec.Body.String())
	}

	// 4. Start token deposit for 5x5 slots -> validate rosaria://pay URI -> reject fake txid -> accept verified tx_hex.
	depStartBody, _ := json.Marshal(map[string]string{"amount": "0.5"})
	req := httptest.NewRequest(http.MethodPost, "/api/slots/deposit/start", bytes.NewReader(depStartBody))
	req.Header.Set("Authorization", "Bearer "+pollResp.SessionToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("deposit start = %d: %s", rec.Code, rec.Body.String())
	}
	var depResp struct {
		DepID  string `json:"dep_id"`
		Chips  int64  `json:"chips"`
		PayURI string `json:"pay_uri"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &depResp); err != nil || depResp.Chips != 500 {
		t.Fatalf("unexpected depResp: %s", rec.Body.String())
	}
	if err := validatePayURI(depResp.PayURI); err != nil {
		t.Fatalf("invalid slots pay_uri %q: %v", depResp.PayURI, err)
	}

	// Fabricated txid must be rejected.
	fakeTxID := hex.EncodeToString(make([]byte, 32))
	depCB, _ := json.Marshal(map[string]string{"txid": fakeTxID})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/slots/deposit/callback?dep="+depResp.DepID, bytes.NewReader(depCB)))
	if rec.Code == http.StatusOK {
		t.Fatalf("expected fabricated deposit txid to be rejected")
	}

	// Verified payment tx_hex accepted by node succeeds.
	txid, txHex := makePaymentTxHex(t, srv.tipPubKey, types.Coin/2)
	depCB, _ = json.Marshal(map[string]string{"txid": txid, "tx_hex": txHex})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/slots/deposit/callback?dep="+depResp.DepID, bytes.NewReader(depCB)))
	if rec.Code != http.StatusOK {
		t.Fatalf("deposit callback = %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Spin 5x5 slots with 50 chips.
	spinBody, _ := json.Marshal(map[string]int64{"bet": 50})
	req = httptest.NewRequest(http.MethodPost, "/api/slots/spin", bytes.NewReader(spinBody))
	req.Header.Set("Authorization", "Bearer "+pollResp.SessionToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("spin status = %d: %s", rec.Code, rec.Body.String())
	}
	var spinRes slotSpinResult
	if err := json.Unmarshal(rec.Body.Bytes(), &spinRes); err != nil || spinRes.ProofHash == "" || spinRes.Grid[0][0] == "" {
		t.Fatalf("unexpected spin result: %s", rec.Body.String())
	}
	if spinRes.Balance != 500-50+spinRes.TotalWin {
		t.Fatalf("balance mismatch: got %d, want %d", spinRes.Balance, 500-50+spinRes.TotalWin)
	}

	// 6. Verify 5-in-a-row jackpot evaluator.
	var jackpotGrid [5][5]string
	for r := 0; r < 5; r++ {
		for c := 0; c < 5; c++ {
			jackpotGrid[r][c] = "🍒"
		}
	}
	jackpotGrid[0] = [5]string{"👑", "👑", "👑", "👑", "👑"}
	wins, total := evaluateSlots5x5(jackpotGrid, 20)
	if len(wins) == 0 || total <= 0 {
		t.Fatalf("expected jackpot wins, got %d / %d", len(wins), total)
	}
}

func TestRosariaHomeRNACreateAndSwapFlow(t *testing.T) {
	mockRPC := newMockCoreRPC(t)
	defer mockRPC.Close()

	srv, err := newWallServer(mockRPC.URL, "tok", types.NetworkTestnet, "")
	if err != nil {
		t.Fatalf("newWallServer: %v", err)
	}
	h := srv.routes()

	// Unauthenticated pool overwrite must be rejected.
	poolReq := httptest.NewRequest(http.MethodPost, "/api/swap/pool", strings.NewReader(`{"asset_id":"`+strings.Repeat("a", 64)+`","reserve_rsria":"1","reserve_asset":"1"}`))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, poolReq)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/swap/pool, got %d", rec.Code)
	}

	// Guest login to get session token.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/guest", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("guest auth = %d", rec.Code)
	}
	var guest struct {
		SessionToken string `json:"session_token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &guest)

	// 1. Start RNA token creation -> verify 15,000 RSRIA reg fee and valid rosaria://asset-create URI.
	createBody, _ := json.Marshal(map[string]any{
		"name":           "Rosaria Gold",
		"symbol":         "RGLD",
		"decimals":       6,
		"initial_supply": "10000",
		"max_supply":     "50000",
		"nonce":          42,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/rna/create/start", bytes.NewReader(createBody))
	req.Header.Set("Authorization", "Bearer "+guest.SessionToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("rna create start = %d: %s", rec.Code, rec.Body.String())
	}
	var cResp struct {
		CreateID    string `json:"create_id"`
		AssetID     string `json:"asset_id"`
		RegFeeRSRIA uint64 `json:"reg_fee_rsria"`
		CreateURI   string `json:"create_uri"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cResp); err != nil {
		t.Fatalf("unmarshal create start: %v", err)
	}
	if cResp.RegFeeRSRIA != 15_000 || len(cResp.AssetID) != 64 {
		t.Fatalf("unexpected reg_fee or asset_id: %+v", cResp)
	}
	parsedCreate, err := uri.Parse(cResp.CreateURI)
	if err != nil || parsedCreate.Action != uri.ActionAssetCreate || parsedCreate.AssetSymbol != "RGLD" {
		t.Fatalf("invalid create_uri %q: %v", cResp.CreateURI, err)
	}

	// 2. Seed an AMM pool directly and verify exact integer quote + swap callback.
	srv.mu.Lock()
	srv.swapPools[cResp.AssetID] = &swapPool{
		AssetID:      cResp.AssetID,
		Name:         "Rosaria Gold",
		Symbol:       "RGLD",
		Decimals:     6,
		ReserveRSRIA: 100 * types.Coin,
		ReserveAsset: 10_000 * 1_000_000,
		FeeBps:       defaultSwapFeeBps,
	}
	srv.mu.Unlock()

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/swap/quote?asset_id="+cResp.AssetID+"&direction=rsria_to_rna&amount=1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("swap quote = %d: %s", rec.Code, rec.Body.String())
	}
	var qResp struct {
		AmountOut uint64 `json:"amount_out"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &qResp)
	if qResp.AmountOut == 0 {
		t.Fatalf("expected positive swap output")
	}

	swapBody, _ := json.Marshal(map[string]string{
		"asset_id":  cResp.AssetID,
		"direction": "rsria_to_rna",
		"amount":    "1",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/swap/start", bytes.NewReader(swapBody))
	req.Header.Set("Authorization", "Bearer "+guest.SessionToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("swap start = %d: %s", rec.Code, rec.Body.String())
	}
	var sResp struct {
		SwapID string `json:"swap_id"`
		PayURI string `json:"pay_uri"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sResp)
	if err := validatePayURI(sResp.PayURI); err != nil {
		t.Fatalf("invalid swap pay_uri %q: %v", sResp.PayURI, err)
	}

	// Unverified fake txid must be rejected.
	fakeID := hex.EncodeToString(bytes.Repeat([]byte{0xab}, 32))
	cbBody, _ := json.Marshal(map[string]string{"txid": fakeID})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/swap/callback?sid="+sResp.SwapID, bytes.NewReader(cbBody)))
	if rec.Code == http.StatusOK {
		t.Fatalf("expected unverified swap callback txid to be rejected")
	}

	// Verified payment tx_hex succeeds.
	txidHex, txHex := makePaymentTxHex(t, srv.tipPubKey, types.Coin)
	cbBody, _ = json.Marshal(map[string]string{"txid": txidHex, "tx_hex": txHex})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/swap/callback?sid="+sResp.SwapID, bytes.NewReader(cbBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("swap callback = %d: %s", rec.Code, rec.Body.String())
	}
}
