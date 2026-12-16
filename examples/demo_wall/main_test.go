package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/uri"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
)

func TestDemoWallWalletAuthPostAndOracle(t *testing.T) {
	srv, err := newWallServer("http://127.0.0.1:1", "", types.NetworkTestnet, "")
	if err != nil {
		t.Fatalf("newWallServer: %v", err)
	}
	h := srv.routes()

	// 1. Request auth challenge and validate generated rosaria://sign URI.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/challenge", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("challenge status = %d", rec.Code)
	}
	var chResp struct {
		Challenge string `json:"challenge"`
		SignURI   string `json:"sign_uri"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &chResp); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}
	parsedSign, err := uri.Parse(chResp.SignURI)
	if err != nil || parsedSign.Action != uri.ActionSign || parsedSign.Challenge != chResp.Challenge {
		t.Fatalf("invalid sign_uri %q (err=%v)", chResp.SignURI, err)
	}

	// 2. Sign challenge using a real RosariaConnect wallet.
	seed, err := wallet.NewSeed()
	if err != nil {
		t.Fatalf("NewSeed: %v", err)
	}
	w, err := wallet.New(seed, types.NetworkTestnet)
	if err != nil {
		t.Fatalf("wallet.New: %v", err)
	}
	pubHex, sigHex, err := w.SignAuthChallenge(chResp.Challenge)
	if err != nil {
		t.Fatalf("SignAuthChallenge: %v", err)
	}

	// 3. Verify Schnorr signature and obtain session token.
	verifyBody, _ := json.Marshal(map[string]string{
		"challenge": chResp.Challenge,
		"pubkey":    pubHex,
		"signature": sigHex,
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/verify", bytes.NewReader(verifyBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("verify status = %d: %s", rec.Code, rec.Body.String())
	}
	var sess struct {
		SessionToken string `json:"session_token"`
		Callsign     string `json:"callsign"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil || sess.SessionToken == "" {
		t.Fatalf("unexpected verify response: %s", rec.Body.String())
	}

	// 4. Replaying the same challenge must be rejected.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/verify", bytes.NewReader(verifyBody)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed challenge, got %d", rec.Code)
	}

	// 5. Unauthenticated post must be rejected.
	postBody, _ := json.Marshal(map[string]string{"sticker": "🔥", "text": "Hello Rosaria!"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/wall", bytes.NewReader(postBody)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated post, got %d", rec.Code)
	}

	// 6. Authenticated post succeeds and returns a valid rosaria://pay boost URI.
	req := httptest.NewRequest(http.MethodPost, "/api/wall", bytes.NewReader(postBody))
	req.Header.Set("Authorization", "Bearer "+sess.SessionToken)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create post status = %d: %s", rec.Code, rec.Body.String())
	}
	var postResp struct {
		Post     wallPost `json:"post"`
		BoostURI string   `json:"boost_uri"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &postResp); err != nil {
		t.Fatalf("unmarshal post: %v", err)
	}
	if postResp.Post.Text != "Hello Rosaria!" || postResp.Post.Sticker != "🔥" {
		t.Fatalf("unexpected post: %+v", postResp.Post)
	}
	if err := validatePayURI(postResp.BoostURI); err != nil {
		t.Fatalf("invalid boost_uri %q: %v", postResp.BoostURI, err)
	}

	// 7. Block Oracle returns deterministic roll in [0..100].
	snap := nodeSnapshot{Online: true, TipHeight: 42, TipHash: "0000abcdef123456"}
	o1 := computeOracle(snap, pubHex)
	o2 := computeOracle(snap, pubHex)
	if o1 != o2 || o1.Roll < 0 || o1.Roll > 100 || o1.Fortune == "" {
		t.Fatalf("unexpected oracle output: %+v vs %+v", o1, o2)
	}
}
