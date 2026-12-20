// Command demo_wall runs a fun interactive RosariaConnect demo web service:
//   - Zero-copy-paste wallet connect & login via rosaria://connect & rosaria://sign + HTTP callback
//   - Live Core API node telemetry (tip height, hash, peers, UTXOs, fee estimate)
//   - Deterministic "Block Oracle" fortune & lucky roll seeded by the latest block hash
//   - Provably-fair 5x5 Mini-Slots with real token deposits via rosaria://pay + auto-callback
//   - Graffiti Wall with VIP Gold post boosting via rosaria://pay + Merkle proof check
package main

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/uri"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

//go:embed index.html
var webFS embed.FS

const (
	maxWallPosts     = 200
	maxChallenges    = 1024
	maxSessions      = 1024
	challengeTTL     = 10 * time.Minute
	sessionTTL       = 24 * time.Hour
	maxPostBodyChars = 280
	chipsPerRSRIA    = 1000
)

type wallPost struct {
	ID          uint64 `json:"id"`
	AuthorPub   string `json:"author_pub"`
	Callsign    string `json:"callsign"`
	Sticker     string `json:"sticker"`
	Text        string `json:"text"`
	Gold        bool   `json:"gold"`
	GoldTxID    string `json:"gold_txid,omitempty"`
	GoldHeight  uint64 `json:"gold_height,omitempty"`
	BlockHeight uint64 `json:"block_height"`
	CreatedAt   int64  `json:"created_at"`
}

type nodeSnapshot struct {
	Online      bool   `json:"online"`
	NetworkID   uint32 `json:"network_id"`
	TipHeight   uint64 `json:"tip_height"`
	TipHash     string `json:"tip_hash"`
	UTXOCount   int    `json:"utxo_count"`
	PeersCount  int    `json:"peers_count"`
	EstFee      uint64 `json:"est_fee"`
	RPCEndpoint string `json:"rpc_endpoint"`
	TipPubKey   string `json:"tip_pubkey"`
	Error       string `json:"error,omitempty"`
}

type oracleResult struct {
	BlockHeight uint64 `json:"block_height"`
	BlockHash   string `json:"block_hash"`
	Roll        int    `json:"roll"`
	Tier        string `json:"tier"`
	Fortune     string `json:"fortune"`
	SeededLive  bool   `json:"seeded_live"`
}

type sessionInfo struct {
	PubKey    string
	Callsign  string
	DemoKey   bool
	ExpiresAt time.Time
}

type pendingAuth struct {
	Challenge    string
	SessionToken string
	PubKey       string
	Callsign     string
	Done         bool
	ExpiresAt    time.Time
}

type pendingDeposit struct {
	ID          string
	PubKey      string
	AmountStr   string
	AmountUnits uint64
	Chips       int64
	TxID        string
	Credited    bool
	ExpiresAt   time.Time
}

type slotWinLine struct {
	Name   string   `json:"name"`
	Symbol string   `json:"symbol"`
	Count  int      `json:"count"`
	Payout int64    `json:"payout"`
	Cells  [][2]int `json:"cells"`
}

type slotSpinResult struct {
	Grid        [5][5]string  `json:"grid"`
	Bet         int64         `json:"bet"`
	TotalWin    int64         `json:"total_win"`
	Balance     int64         `json:"balance"`
	Wins        []slotWinLine `json:"wins"`
	BlockHeight uint64        `json:"block_height"`
	ProofHash   string        `json:"proof_hash"`
}

type wallServer struct {
	client     *rosaria.Client
	rpcURL     string
	rpcToken   string
	adminToken string
	networkID  uint32
	tipPubKey  string
	housePriv  *secp256k1.PrivateKey

	mu             sync.Mutex
	nextID         uint64
	posts          []wallPost
	challenges     map[string]time.Time
	sessions       map[string]sessionInfo
	pendingAuths   map[string]*pendingAuth
	pendingDeps    map[string]*pendingDeposit
	pendingCreates map[string]*pendingAssetCreate
	pendingSwaps   map[string]*swapOrder
	swapPools      map[string]*swapPool
	recentSwaps    []swapOrder
	creditedTxIDs  map[string]bool
	chipBalances   map[string]int64
	spinNonces     map[string]uint64
}

func newWallServer(rpcURL, token string, networkID uint32, tipPubKey string) (*wallServer, error) {
	if tipPubKey == "" {
		_, pub, err := crypto.GenerateKey()
		if err != nil {
			return nil, err
		}
		tipPubKey = hex.EncodeToString(pub[:])
	} else if _, err := crypto.ParsePubKeyHex(tipPubKey); err != nil {
		return nil, fmt.Errorf("invalid tip-pubkey: %w", err)
	}
	if networkID == 0 {
		networkID = types.NetworkTestnet
	}
	s := &wallServer{
		client:         rosaria.NewClient(rpcURL, token),
		rpcURL:         rpcURL,
		rpcToken:       token,
		adminToken:     randomHex(16),
		networkID:      networkID,
		tipPubKey:      tipPubKey,
		challenges:     make(map[string]time.Time),
		sessions:       make(map[string]sessionInfo),
		pendingAuths:   make(map[string]*pendingAuth),
		pendingDeps:    make(map[string]*pendingDeposit),
		pendingCreates: make(map[string]*pendingAssetCreate),
		pendingSwaps:   make(map[string]*swapOrder),
		swapPools:      make(map[string]*swapPool),
		creditedTxIDs:  make(map[string]bool),
		chipBalances:   make(map[string]int64),
		spinNonces:     make(map[string]uint64),
	}
	s.posts = []wallPost{
		{
			ID:        1,
			AuthorPub: tipPubKey,
			Callsign:  "Genesis Cat #0001",
			Sticker:   "⛏️",
			Text:      "Добро пожаловать в Rosaria Home! Подключай кошелёк в один тап, выпускай свои RNA-токены (15 000 RSRIA), свапай RSRIA ⇄ RNA, пиши на стене и крути 5x5 Arcade.",
			Gold:      true,
			CreatedAt: time.Now().Unix(),
		},
	}
	s.nextID = 1
	return s, nil
}

func (s *wallServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleIndex)
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /api/wall", s.handleGetWall)
	mux.HandleFunc("POST /api/auth/challenge", s.handleAuthChallenge)
	mux.HandleFunc("POST /api/auth/callback", s.handleAuthCallback)
	mux.HandleFunc("GET /api/auth/poll", s.handleAuthPoll)
	mux.HandleFunc("POST /api/auth/verify", s.handleAuthVerify)
	mux.HandleFunc("POST /api/auth/guest", s.handleAuthGuest)
	mux.HandleFunc("GET /api/me", s.handleMe)
	mux.HandleFunc("POST /api/wall", s.handleCreatePost)
	mux.HandleFunc("POST /api/wall/boost", s.handleBoostPost)
	mux.HandleFunc("GET /api/oracle", s.handleOracle)
	mux.HandleFunc("GET /api/slots/state", s.handleSlotsState)
	mux.HandleFunc("POST /api/slots/faucet", s.handleSlotsFaucet)
	mux.HandleFunc("POST /api/slots/deposit/start", s.handleSlotsDepositStart)
	mux.HandleFunc("POST /api/slots/deposit/callback", s.handleSlotsDepositCallback)
	mux.HandleFunc("GET /api/slots/deposit/poll", s.handleSlotsDepositPoll)
	mux.HandleFunc("POST /api/slots/spin", s.handleSlotsSpin)
	s.registerRNASwapRoutes(mux)
	return mux
}

func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "127.0.0.1:8080"
	}
	return scheme + "://" + host
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *wallServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data, err := webFS.ReadFile("index.html")
	if err != nil {
		http.Error(w, "missing ui", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(data)
}

func (s *wallServer) queryNode(ctx context.Context) nodeSnapshot {
	snap := nodeSnapshot{
		NetworkID:   s.networkID,
		RPCEndpoint: s.rpcURL,
		TipPubKey:   s.tipPubKey,
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	info, err := s.client.GetNetworkInfo(cctx)
	if err != nil {
		snap.Error = err.Error()
		return snap
	}
	snap.Online = true
	snap.NetworkID = info.NetworkID
	snap.TipHeight = info.TipHeight
	snap.TipHash = info.TipHash
	snap.UTXOCount = info.UTXOCount
	snap.PeersCount = info.PeersCount
	if fee, err := s.client.EstimateFee(cctx, 350); err == nil {
		snap.EstFee = fee
	}
	return snap
}

func (s *wallServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	snap := s.queryNode(r.Context())
	q := url.Values{}
	q.Set("name", "Rosaria Home")
	q.Set("rpc", s.rpcURL)
	q.Set("scope", "sign")
	connectURI := "rosaria://connect?" + q.Encode()
	writeJSON(w, http.StatusOK, map[string]any{
		"node":              snap,
		"connect_uri":       connectURI,
		"asset_reg_fee":     ledger.AssetCreateMinRegFee / types.Coin,
		"house_live_payout": s.housePriv != nil,
	})
}

func (s *wallServer) handleGetWall(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	out := make([]wallPost, len(s.posts))
	copy(out, s.posts)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"posts":      out,
		"tip_pubkey": s.tipPubKey,
	})
}

func (s *wallServer) handleAuthChallenge(w http.ResponseWriter, r *http.Request) {
	sid := randomHex(12)
	challenge := "rosaria-wall-" + randomHex(16)
	now := time.Now()
	exp := now.Add(challengeTTL)

	s.mu.Lock()
	if len(s.challenges) >= maxChallenges {
		for k, e := range s.challenges {
			if now.After(e) {
				delete(s.challenges, k)
			}
		}
		if len(s.challenges) >= maxChallenges {
			clear(s.challenges)
		}
	}
	if len(s.pendingAuths) >= maxChallenges {
		clear(s.pendingAuths)
	}
	s.challenges[challenge] = exp
	s.pendingAuths[sid] = &pendingAuth{Challenge: challenge, ExpiresAt: exp}
	s.mu.Unlock()

	cbURL := requestBaseURL(r) + "/api/auth/callback?sid=" + url.QueryEscape(sid)

	connectQ := url.Values{}
	connectQ.Set("name", "Rosaria Wall & 5x5 Arcade")
	connectQ.Set("rpc", s.rpcURL)
	connectQ.Set("challenge", challenge)
	connectQ.Set("callback", cbURL)
	connectQ.Set("scope", "sign")
	connectURI := "rosaria://connect?" + connectQ.Encode()

	signQ := url.Values{}
	signQ.Set("name", "Rosaria Wall & 5x5 Arcade")
	signQ.Set("challenge", challenge)
	signQ.Set("callback", cbURL)
	signURI := "rosaria://sign?" + signQ.Encode()

	writeJSON(w, http.StatusOK, map[string]any{
		"sid":         sid,
		"challenge":   challenge,
		"connect_uri": connectURI,
		"sign_uri":    signURI,
		"expires":     exp.Unix(),
	})
}

func (s *wallServer) verifySchnorrLogin(ctx context.Context, challenge, pubHex, sigHex string) (string, error) {
	s.mu.Lock()
	exp, ok := s.challenges[challenge]
	if ok {
		delete(s.challenges, challenge)
	}
	s.mu.Unlock()
	if !ok || time.Now().After(exp) {
		return "", errors.New("challenge expired or unknown — request a fresh one")
	}

	pub, err := crypto.ParsePubKeyHex(pubHex)
	if err != nil {
		return "", errors.New("invalid compressed secp256k1 pubkey hex")
	}
	sigBytes, err := hex.DecodeString(sigHex)
	if err != nil || len(sigBytes) != crypto.SignatureSize {
		return "", errors.New("invalid 64-byte Schnorr signature hex")
	}
	var sig [crypto.SignatureSize]byte
	copy(sig[:], sigBytes)

	netIDs := []uint32{s.networkID, types.NetworkTestnet, types.NetworkRegtest, types.NetworkMainnet}
	if snap := s.queryNode(ctx); snap.Online {
		netIDs = append([]uint32{snap.NetworkID}, netIDs...)
	}
	for _, nid := range netIDs {
		digest := crypto.TaggedHash(
			crypto.DomainTag(nid, types.CurrentSchemaVersion, "service-auth"),
			[]byte(challenge),
		)
		if crypto.Verify(pub, digest, sig) == nil {
			return hex.EncodeToString(pub[:]), nil
		}
	}
	return "", errors.New("Schnorr signature verification failed")
}

// handleAuthCallback receives the automatic HTTP POST from the mobile wallet after Swipe-to-Confirm.
func (s *wallServer) handleAuthCallback(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sid"))
	if sid == "" {
		writeErr(w, http.StatusBadRequest, "missing sid")
		return
	}
	var req struct {
		Challenge string `json:"challenge"`
		PubKey    string `json:"pubkey"`
		Signature string `json:"signature"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	s.mu.Lock()
	pa, ok := s.pendingAuths[sid]
	s.mu.Unlock()
	if !ok || time.Now().After(pa.ExpiresAt) {
		writeErr(w, http.StatusUnauthorized, "login session expired")
		return
	}
	ch := strings.TrimSpace(req.Challenge)
	if ch == "" {
		ch = pa.Challenge
	}
	if ch != pa.Challenge {
		writeErr(w, http.StatusUnauthorized, "challenge mismatch")
		return
	}
	pubHex, err := s.verifySchnorrLogin(r.Context(), ch, strings.TrimSpace(req.PubKey), strings.TrimSpace(req.Signature))
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	sess := s.createSession(pubHex, false)
	s.mu.Lock()
	pa.Done = true
	pa.SessionToken = sess["session_token"].(string)
	pa.PubKey = pubHex
	pa.Callsign = sess["callsign"].(string)
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "callsign": pa.Callsign})
}

func (s *wallServer) handleAuthPoll(w http.ResponseWriter, r *http.Request) {
	sid := strings.TrimSpace(r.URL.Query().Get("sid"))
	s.mu.Lock()
	pa, ok := s.pendingAuths[sid]
	if !ok || time.Now().After(pa.ExpiresAt) {
		delete(s.pendingAuths, sid)
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	if !pa.Done {
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"done": false})
		return
	}
	resp := map[string]any{
		"done":          true,
		"session_token": pa.SessionToken,
		"pubkey":        pa.PubKey,
		"callsign":      pa.Callsign,
	}
	delete(s.pendingAuths, sid)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (s *wallServer) handleAuthVerify(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Challenge string `json:"challenge"`
		PubKey    string `json:"pubkey"`
		Signature string `json:"signature"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	pubHex, err := s.verifySchnorrLogin(r.Context(), strings.TrimSpace(req.Challenge), strings.TrimSpace(req.PubKey), strings.TrimSpace(req.Signature))
	if err != nil {
		writeErr(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.createSession(pubHex, false))
}

func (s *wallServer) handleAuthGuest(w http.ResponseWriter, r *http.Request) {
	priv, pub, err := crypto.GenerateKey()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "keygen failed")
		return
	}
	challenge := fmt.Sprintf("guest-%d", time.Now().UnixNano())
	digest := crypto.TaggedHash(
		crypto.DomainTag(s.networkID, types.CurrentSchemaVersion, "service-auth"),
		[]byte(challenge),
	)
	sig, err := crypto.Sign(priv, digest)
	if err != nil || crypto.Verify(pub, digest, sig) != nil {
		writeErr(w, http.StatusInternalServerError, "self-verify failed")
		return
	}
	pubHex := hex.EncodeToString(pub[:])
	s.mu.Lock()
	if s.chipBalances[pubHex] == 0 {
		s.chipBalances[pubHex] = 100
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, s.createSession(pubHex, true))
}

func (s *wallServer) createSession(pubHex string, demo bool) map[string]any {
	token := randomHex(16)
	callsign := makeCallsign(pubHex)
	now := time.Now()

	s.mu.Lock()
	if len(s.sessions) >= maxSessions {
		for k, v := range s.sessions {
			if now.After(v.ExpiresAt) {
				delete(s.sessions, k)
			}
		}
		if len(s.sessions) >= maxSessions {
			clear(s.sessions)
		}
	}
	s.sessions[token] = sessionInfo{
		PubKey:    pubHex,
		Callsign:  callsign,
		DemoKey:   demo,
		ExpiresAt: now.Add(sessionTTL),
	}
	s.mu.Unlock()

	return map[string]any{
		"session_token": token,
		"pubkey":        pubHex,
		"callsign":      callsign,
		"demo_key":      demo,
	}
}

func (s *wallServer) authSession(r *http.Request) (sessionInfo, bool) {
	tok := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if tok == "" {
		return sessionInfo{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[tok]
	if !ok || time.Now().After(sess.ExpiresAt) {
		delete(s.sessions, tok)
		return sessionInfo{}, false
	}
	return sess, true
}

func (s *wallServer) handleMe(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authSession(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "not signed in")
		return
	}
	var balance uint64
	var utxoCount int
	assetBalances := make(map[string]uint64)
	cctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if utxos, err := s.client.GetUTXO(cctx, sess.PubKey); err == nil {
		for _, u := range utxos {
			if u.AssetID == "" {
				utxoCount++
				balance += u.Value
			} else {
				assetBalances[strings.ToLower(u.AssetID)] += u.Value
			}
		}
	}
	assetMeta := make(map[string]rosaria.AssetInfo)
	if list, err := s.client.ListAssets(cctx); err == nil {
		for _, a := range list {
			assetMeta[strings.ToLower(a.AssetID)] = a
		}
	}
	assetsView := make([]map[string]any, 0, len(assetBalances))
	for aid, val := range assetBalances {
		meta := assetMeta[aid]
		assetsView = append(assetsView, map[string]any{
			"asset_id":          aid,
			"name":              meta.Name,
			"symbol":            meta.Symbol,
			"decimals":          meta.Decimals,
			"balance":           val,
			"formatted_balance": wallet.FormatAssetAmount(val, meta.Decimals),
		})
	}
	s.mu.Lock()
	chips := s.chipBalances[sess.PubKey]
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"pubkey":     sess.PubKey,
		"callsign":   sess.Callsign,
		"demo_key":   sess.DemoKey,
		"balance":    balance,
		"utxo_count": utxoCount,
		"assets":     assetsView,
		"chips":      chips,
	})
}

func (s *wallServer) handleCreatePost(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authSession(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "sign in with your wallet first")
		return
	}
	var req struct {
		Sticker string `json:"sticker"`
		Text    string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	text := strings.TrimSpace(req.Text)
	if text == "" || len([]rune(text)) > maxPostBodyChars {
		writeErr(w, http.StatusBadRequest, "message must be 1..280 characters")
		return
	}
	sticker := sanitizeSticker(req.Sticker)
	snap := s.queryNode(r.Context())

	s.mu.Lock()
	s.nextID++
	post := wallPost{
		ID:          s.nextID,
		AuthorPub:   sess.PubKey,
		Callsign:    sess.Callsign,
		Sticker:     sticker,
		Text:        text,
		BlockHeight: snap.TipHeight,
		CreatedAt:   time.Now().Unix(),
	}
	s.posts = append([]wallPost{post}, s.posts...)
	if len(s.posts) > maxWallPosts {
		s.posts = s.posts[:maxWallPosts]
	}
	s.mu.Unlock()

	payURI := s.buildBoostURI(post.ID)
	writeJSON(w, http.StatusCreated, map[string]any{
		"post":      post,
		"boost_uri": payURI,
	})
}

func (s *wallServer) buildBoostURI(postID uint64) string {
	q := url.Values{}
	q.Set("name", "Rosaria Wall VIP")
	q.Set("to", s.tipPubKey)
	q.Set("amount", "0.01")
	q.Set("memo", fmt.Sprintf("wall:%d", postID))
	return "rosaria://pay?" + q.Encode()
}

func (s *wallServer) handleBoostPost(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PostID uint64 `json:"post_id"`
		TxID   string `json:"txid"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	txid := strings.TrimSpace(req.TxID)
	if len(txid) != 64 {
		writeErr(w, http.StatusBadRequest, "txid must be 64-char hex")
		return
	}
	if _, err := hex.DecodeString(txid); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid txid hex")
		return
	}

	cctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	verifiedTxID, blockHeight, blockHash, err := s.verifyPaymentTx(cctx, txid, "", "", 1, true)
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("payment verification failed: %v", err))
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.creditedTxIDs[verifiedTxID] {
		writeErr(w, http.StatusConflict, "txid already used")
		return
	}
	for i := range s.posts {
		if s.posts[i].ID == req.PostID {
			s.creditedTxIDs[verifiedTxID] = true
			s.posts[i].Gold = true
			s.posts[i].GoldTxID = verifiedTxID
			s.posts[i].GoldHeight = blockHeight
			writeJSON(w, http.StatusOK, map[string]any{
				"post":         s.posts[i],
				"block_height": blockHeight,
				"block_hash":   blockHash,
			})
			return
		}
	}
	writeErr(w, http.StatusNotFound, "post not found")
}

// --- 5x5 Mini-Slots with Token Deposits ---

func (s *wallServer) handleSlotsState(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authSession(r)
	var chips int64
	if ok {
		s.mu.Lock()
		chips = s.chipBalances[sess.PubKey]
		s.mu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"signed_in":       ok,
		"chips":           chips,
		"chips_per_rsria": chipsPerRSRIA,
		"house_pubkey":    s.tipPubKey,
	})
}

func (s *wallServer) handleSlotsFaucet(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authSession(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "sign in first")
		return
	}
	s.mu.Lock()
	s.chipBalances[sess.PubKey] += 100
	bal := s.chipBalances[sess.PubKey]
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"chips": bal})
}

func (s *wallServer) handleSlotsDepositStart(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authSession(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "sign in first")
		return
	}
	var req struct {
		Amount string `json:"amount"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	amtStr := strings.TrimSpace(req.Amount)
	if amtStr == "" {
		amtStr = "0.1"
	}
	f, err := strconv.ParseFloat(amtStr, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f > 10000 {
		writeErr(w, http.StatusBadRequest, "amount must be between 0.001 and 10000 RSRIA")
		return
	}
	chips := int64(math.Round(f * chipsPerRSRIA))
	if chips < 1 {
		chips = 1
	}

	amtUnits, err := wallet.ParseAssetAmount(amtStr, 12)
	if err != nil || amtUnits == 0 {
		writeErr(w, http.StatusBadRequest, "invalid RSRIA amount")
		return
	}
	depID := randomHex(10)
	exp := time.Now().Add(15 * time.Minute)
	s.mu.Lock()
	if len(s.pendingDeps) >= maxChallenges {
		clear(s.pendingDeps)
	}
	s.pendingDeps[depID] = &pendingDeposit{
		ID:          depID,
		PubKey:      sess.PubKey,
		AmountStr:   amtStr,
		AmountUnits: amtUnits,
		Chips:       chips,
		ExpiresAt:   exp,
	}
	s.mu.Unlock()

	cbURL := requestBaseURL(r) + "/api/slots/deposit/callback?dep=" + url.QueryEscape(depID)
	q := url.Values{}
	q.Set("name", "Rosaria 5x5 Slots")
	q.Set("to", s.tipPubKey)
	q.Set("amount", amtStr)
	q.Set("memo", "dep:"+depID)
	q.Set("callback", cbURL)
	payURI := "rosaria://pay?" + q.Encode()

	writeJSON(w, http.StatusOK, map[string]any{
		"dep_id":  depID,
		"amount":  amtStr,
		"chips":   chips,
		"pay_uri": payURI,
	})
}

func (s *wallServer) handleSlotsDepositCallback(w http.ResponseWriter, r *http.Request) {
	depID := strings.TrimSpace(r.URL.Query().Get("dep"))
	if depID == "" {
		writeErr(w, http.StatusBadRequest, "missing dep id")
		return
	}
	var req struct {
		TxID  string `json:"txid"`
		TxHex string `json:"tx_hex"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	txid := strings.TrimSpace(req.TxID)
	if len(txid) != 64 {
		writeErr(w, http.StatusBadRequest, "txid must be 64-char hex")
		return
	}
	if _, err := hex.DecodeString(txid); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid txid hex")
		return
	}

	s.mu.Lock()
	dep, ok := s.pendingDeps[depID]
	if !ok || time.Now().After(dep.ExpiresAt) {
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "deposit session expired")
		return
	}
	if dep.Credited {
		bal := s.chipBalances[dep.PubKey]
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "chips": bal})
		return
	}
	minAmt := dep.AmountUnits
	s.mu.Unlock()

	cctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	verifiedTxID, _, _, err := s.verifyPaymentTx(cctx, txid, req.TxHex, "", minAmt, false)
	cancel()
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("unverified deposit transaction: %v", err))
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	dep, ok = s.pendingDeps[depID]
	if !ok || time.Now().After(dep.ExpiresAt) {
		writeErr(w, http.StatusNotFound, "deposit session expired")
		return
	}
	if dep.Credited {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "chips": s.chipBalances[dep.PubKey]})
		return
	}
	if s.creditedTxIDs[verifiedTxID] {
		writeErr(w, http.StatusConflict, "txid already credited")
		return
	}
	s.creditedTxIDs[verifiedTxID] = true
	dep.TxID = verifiedTxID
	dep.Credited = true
	s.chipBalances[dep.PubKey] += dep.Chips
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"txid":  verifiedTxID,
		"added": dep.Chips,
		"chips": s.chipBalances[dep.PubKey],
	})
}

func (s *wallServer) handleSlotsDepositPoll(w http.ResponseWriter, r *http.Request) {
	depID := strings.TrimSpace(r.URL.Query().Get("dep"))
	s.mu.Lock()
	defer s.mu.Unlock()
	dep, ok := s.pendingDeps[depID]
	if !ok || time.Now().After(dep.ExpiresAt) {
		delete(s.pendingDeps, depID)
		writeErr(w, http.StatusNotFound, "deposit not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"credited": dep.Credited,
		"txid":     dep.TxID,
		"added":    dep.Chips,
		"chips":    s.chipBalances[dep.PubKey],
	})
}

var slotReelSymbols = []string{
	"🍒", "🍒", "🍒", "🍒",
	"🍋", "🍋", "🍋", "🍋",
	"⚡", "⚡", "⚡",
	"⛏️", "⛏️", "⛏️",
	"💎", "💎",
	"🔥", "🔥",
	"👑",
}

var slotSymbolMultiplier = map[string]int64{
	"🍒":  1,
	"🍋":  1,
	"⚡":  2,
	"⛏️": 2,
	"💎":  4,
	"🔥":  5,
	"👑":  10,
}

func (s *wallServer) handleSlotsSpin(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authSession(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "sign in first")
		return
	}
	var req struct {
		Bet int64 `json:"bet"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Bet < 1 || req.Bet > 10000 {
		writeErr(w, http.StatusBadRequest, "bet must be 1..10000 chips")
		return
	}

	snap := s.queryNode(r.Context())
	blockHash := snap.TipHash
	if blockHash == "" {
		blockHash = "offline-slots-seed"
	}

	s.mu.Lock()
	bal := s.chipBalances[sess.PubKey]
	if bal < req.Bet {
		s.mu.Unlock()
		writeErr(w, http.StatusPaymentRequired, "недостаточно фишек — депни RSRIA через кошелёк или возьми тестовые фишки")
		return
	}
	s.chipBalances[sess.PubKey] = bal - req.Bet
	s.spinNonces[sess.PubKey]++
	nonce := s.spinNonces[sess.PubKey]
	s.mu.Unlock()

	var nbuf [8]byte
	binary.LittleEndian.PutUint64(nbuf[:], nonce)
	proof := crypto.TaggedHash("RosariaConnect/Slots5x5/v1", []byte(blockHash), []byte(sess.PubKey), nbuf[:])

	var grid [5][5]string
	for row := 0; row < 5; row++ {
		for col := 0; col < 5; col++ {
			idx := row*5 + col
			cellHash := crypto.TaggedHash("RosariaConnect/Slots5x5/cell", proof[:], []byte{byte(idx)})
			grid[row][col] = slotReelSymbols[int(cellHash[0])%len(slotReelSymbols)]
		}
	}

	wins, totalWin := evaluateSlots5x5(grid, req.Bet)

	s.mu.Lock()
	s.chipBalances[sess.PubKey] += totalWin
	newBal := s.chipBalances[sess.PubKey]
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, slotSpinResult{
		Grid:        grid,
		Bet:         req.Bet,
		TotalWin:    totalWin,
		Balance:     newBal,
		Wins:        wins,
		BlockHeight: snap.TipHeight,
		ProofHash:   hex.EncodeToString(proof[:]),
	})
}

func evaluateSlots5x5(grid [5][5]string, bet int64) ([]slotWinLine, int64) {
	type lineDef struct {
		name  string
		cells [5][2]int
	}
	lines := make([]lineDef, 0, 12)
	for r := 0; r < 5; r++ {
		lines = append(lines, lineDef{
			name:  fmt.Sprintf("Row %d", r+1),
			cells: [5][2]int{{r, 0}, {r, 1}, {r, 2}, {r, 3}, {r, 4}},
		})
	}
	for c := 0; c < 5; c++ {
		lines = append(lines, lineDef{
			name:  fmt.Sprintf("Col %d", c+1),
			cells: [5][2]int{{0, c}, {1, c}, {2, c}, {3, c}, {4, c}},
		})
	}
	lines = append(lines,
		lineDef{name: "Diag ↘", cells: [5][2]int{{0, 0}, {1, 1}, {2, 2}, {3, 3}, {4, 4}}},
		lineDef{name: "Diag ↙", cells: [5][2]int{{0, 4}, {1, 3}, {2, 2}, {3, 1}, {4, 0}}},
	)

	var wins []slotWinLine
	var total int64
	for _, ln := range lines {
		// Find longest contiguous run of >= 3 matching symbols on this 5-cell line.
		bestLen := 1
		bestStart := 0
		curLen := 1
		curStart := 0
		for i := 1; i < 5; i++ {
			p := ln.cells[i-1]
			c := ln.cells[i]
			if grid[c[0]][c[1]] == grid[p[0]][p[1]] {
				curLen++
				if curLen > bestLen {
					bestLen = curLen
					bestStart = curStart
				}
			} else {
				curLen = 1
				curStart = i
			}
		}
		if bestLen >= 3 {
			symCell := ln.cells[bestStart]
			sym := grid[symCell[0]][symCell[1]]
			mult := slotSymbolMultiplier[sym]
			if mult == 0 {
				mult = 1
			}
			lenFactor := int64(1)
			switch bestLen {
			case 4:
				lenFactor = 3
			case 5:
				lenFactor = 10
			}
			payout := (bet * mult * lenFactor) / 2
			if payout < 1 {
				payout = 1
			}
			winCells := make([][2]int, 0, bestLen)
			for i := bestStart; i < bestStart+bestLen; i++ {
				winCells = append(winCells, ln.cells[i])
			}
			wins = append(wins, slotWinLine{
				Name:   ln.name,
				Symbol: sym,
				Count:  bestLen,
				Payout: payout,
				Cells:  winCells,
			})
			total += payout
		}
	}
	return wins, total
}

func (s *wallServer) handleOracle(w http.ResponseWriter, r *http.Request) {
	pub := strings.TrimSpace(r.URL.Query().Get("pubkey"))
	if sess, ok := s.authSession(r); ok && pub == "" {
		pub = sess.PubKey
	}
	if pub == "" {
		pub = s.tipPubKey
	}
	snap := s.queryNode(r.Context())
	res := computeOracle(snap, pub)
	writeJSON(w, http.StatusOK, res)
}

var fortunes = []string{
	"Твой следующий блок найдётся быстрее, чем остынет чай.",
	"LWMA-120 сегодня на твоей стороне — сложность шепчет «копай».",
	"Осторожно: сосед по Wi-Fi тоже включил майнер на телефоне.",
	"Идеальный день, чтобы выпустить собственный RNA-токен для друзей.",
	"Твой UTXO-сет чист, как утренний горный воздух.",
	"Секретное сообщение в E2EE-релее принесёт хорошие новости.",
	"Не забудь сделать бэкап сид-фразы — и удача умножится на два.",
	"Хешрейт растёт, а батарея держится. Магия чистого Go!",
	"Сегодняшняя комиссия настолько мала, что её не видно в микроскоп.",
	"Звёзды сошлись в корень дерева Меркла: пора крутануть 5x5 слоты!",
	"Кто рано запускает ноду, тому достаётся первый блок эпохи.",
	"Пиры в локалке уже ищут тебя по UDP :19779.",
}

func computeOracle(snap nodeSnapshot, pubHex string) oracleResult {
	blockHash := snap.TipHash
	if blockHash == "" {
		blockHash = "offline-genesis-seed"
	}
	h := crypto.TaggedHash("RosariaConnect/DemoWall/Oracle/v1", []byte(blockHash), []byte(pubHex))
	v := binary.LittleEndian.Uint64(h[:8])
	roll := int(v % 101)
	fortune := fortunes[int((v>>16)%uint64(len(fortunes)))]

	tier := "COMMON"
	switch {
	case roll >= 95:
		tier = "MYTHIC ✨"
	case roll >= 80:
		tier = "LEGENDARY 🔥"
	case roll >= 55:
		tier = "RARE 💎"
	case roll <= 10:
		tier = "REKT 💀"
	}
	return oracleResult{
		BlockHeight: snap.TipHeight,
		BlockHash:   blockHash,
		Roll:        roll,
		Tier:        tier,
		Fortune:     fortune,
		SeededLive:  snap.Online,
	}
}

func makeCallsign(pubHex string) string {
	adjs := []string{"Cosmic", "Neon", "Silent", "Turbo", "Lucky", "Shadow", "Solar", "Quantum", "Pixel", "Iron", "Cyber", "Crystal"}
	nouns := []string{"Miner", "Node", "Fox", "Relay", "Validator", "Cat", "Wizard", "Otter", "Falcon", "Byte", "Comet", "Lynx"}
	h := crypto.TaggedHash("RosariaConnect/DemoWall/Callsign", []byte(pubHex))
	a := adjs[int(h[0])%len(adjs)]
	n := nouns[int(h[1])%len(nouns)]
	tag := hex.EncodeToString(h[2:4])
	return fmt.Sprintf("%s %s #%s", a, n, strings.ToUpper(tag))
}

func sanitizeSticker(s string) string {
	allowed := map[string]bool{
		"🚀": true, "⛏️": true, "💎": true, "🔥": true,
		"🐱": true, "⚡": true, "🌈": true, "🧠": true,
	}
	if allowed[s] {
		return s
	}
	return "🚀"
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func validatePayURI(raw string) error {
	req, err := uri.Parse(raw)
	if err != nil {
		return err
	}
	if req.Action != uri.ActionPay {
		return errors.New("expected pay action")
	}
	return nil
}

func main() {
	listen := flag.String("listen", "0.0.0.0:8080", "HTTP listen address (use 0.0.0.0:8080 for LAN phones)")
	rpcURL := flag.String("rpc", "http://127.0.0.1:19778", "RosariaConnect Core API endpoint")
	token := flag.String("token", "", "optional Core API Bearer token")
	netID := flag.Uint("network", uint(types.NetworkTestnet), "network_id (1=mainnet, 2=devnet, 3=regtest)")
	tipPub := flag.String("tip-pubkey", "", "optional 33-byte compressed pubkey hex for VIP tip jar / slots / swap house")
	houseKeyFile := flag.String("house-key-file", "", "optional rosariad keygen JSON file for live devnet Swap L1 counter-payouts")
	adminToken := flag.String("admin-token", "", "optional admin token for privileged swap pool management (random if empty)")
	flag.Parse()

	var housePriv *secp256k1.PrivateKey
	effectiveTipPub := *tipPub
	if strings.TrimSpace(*houseKeyFile) != "" {
		priv, pubHex, err := loadHouseKeyFile(*houseKeyFile)
		if err != nil {
			log.Fatalf("load house-key-file: %v", err)
		}
		housePriv = priv
		if effectiveTipPub == "" {
			effectiveTipPub = pubHex
		}
	}

	srv, err := newWallServer(*rpcURL, *token, uint32(*netID), effectiveTipPub)
	if err != nil {
		log.Fatalf("init demo_wall: %v", err)
	}
	if strings.TrimSpace(*adminToken) != "" {
		srv.adminToken = strings.TrimSpace(*adminToken)
	}
	srv.housePriv = housePriv
	if err := validatePayURI(srv.buildBoostURI(1)); err != nil {
		log.Fatalf("invalid pay uri: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("Rosaria Home running on http://%s (Core API: %s, liveSwapPayout=%v)", *listen, *rpcURL, housePriv != nil)
	log.Printf("House / Tip Jar PubKey: %s", srv.tipPubKey)
	log.Printf("Admin Token (POST /api/swap/pool): %s", srv.adminToken)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
