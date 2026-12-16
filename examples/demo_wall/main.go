// Command demo_wall runs a fun interactive RosariaConnect demo web service:
//   - Wallet login via rosaria://sign?challenge=... with real Schnorr verification
//   - Live Core API node telemetry (tip height, hash, peers, UTXOs, fee estimate)
//   - Deterministic "Block Oracle" fortune & lucky roll seeded by the latest block hash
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
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/uri"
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

type wallServer struct {
	client    *rosaria.Client
	rpcURL    string
	networkID uint32
	tipPubKey string

	mu         sync.Mutex
	nextID     uint64
	posts      []wallPost
	challenges map[string]time.Time
	sessions   map[string]sessionInfo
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
		client:     rosaria.NewClient(rpcURL, token),
		rpcURL:     rpcURL,
		networkID:  networkID,
		tipPubKey:  tipPubKey,
		challenges: make(map[string]time.Time),
		sessions:   make(map[string]sessionInfo),
	}
	s.posts = []wallPost{
		{
			ID:        1,
			AuthorPub: tipPubKey,
			Callsign:  "Genesis Cat #0001",
			Sticker:   "⛏️",
			Text:      "Добро пожаловать на Rosaria Wall! Подключи кошелёк через rosaria://sign, испытай удачу в Оракуле блока и оставь свой след.",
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
	mux.HandleFunc("POST /api/auth/verify", s.handleAuthVerify)
	mux.HandleFunc("POST /api/auth/guest", s.handleAuthGuest)
	mux.HandleFunc("GET /api/me", s.handleMe)
	mux.HandleFunc("POST /api/wall", s.handleCreatePost)
	mux.HandleFunc("POST /api/wall/boost", s.handleBoostPost)
	mux.HandleFunc("GET /api/oracle", s.handleOracle)
	return mux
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
	connectURI := fmt.Sprintf("rosaria://connect?name=%s&rpc=%s&scope=sign",
		url.QueryEscape("Rosaria Wall Demo"),
		url.QueryEscape(s.rpcURL),
	)
	writeJSON(w, http.StatusOK, map[string]any{
		"node":        snap,
		"connect_uri": connectURI,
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
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		writeErr(w, http.StatusInternalServerError, "entropy failed")
		return
	}
	challenge := "rosaria-wall-" + hex.EncodeToString(raw[:])
	now := time.Now()

	s.mu.Lock()
	if len(s.challenges) >= maxChallenges {
		for k, exp := range s.challenges {
			if now.After(exp) {
				delete(s.challenges, k)
			}
		}
		if len(s.challenges) >= maxChallenges {
			clear(s.challenges)
		}
	}
	s.challenges[challenge] = now.Add(challengeTTL)
	s.mu.Unlock()

	signURI := "rosaria://sign?challenge=" + url.QueryEscape(challenge)
	writeJSON(w, http.StatusOK, map[string]any{
		"challenge": challenge,
		"sign_uri":  signURI,
		"expires":   now.Add(challengeTTL).Unix(),
	})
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
	req.Challenge = strings.TrimSpace(req.Challenge)
	req.PubKey = strings.TrimSpace(req.PubKey)
	req.Signature = strings.TrimSpace(req.Signature)

	s.mu.Lock()
	exp, ok := s.challenges[req.Challenge]
	if ok {
		delete(s.challenges, req.Challenge)
	}
	s.mu.Unlock()
	if !ok || time.Now().After(exp) {
		writeErr(w, http.StatusUnauthorized, "challenge expired or unknown — request a fresh one")
		return
	}

	pub, err := crypto.ParsePubKeyHex(req.PubKey)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid compressed secp256k1 pubkey hex")
		return
	}
	sigBytes, err := hex.DecodeString(req.Signature)
	if err != nil || len(sigBytes) != crypto.SignatureSize {
		writeErr(w, http.StatusBadRequest, "invalid 64-byte Schnorr signature hex")
		return
	}
	var sig [crypto.SignatureSize]byte
	copy(sig[:], sigBytes)

	// Verify against active network ID (try configured + live node network ID if different).
	netIDs := []uint32{s.networkID}
	if snap := s.queryNode(r.Context()); snap.Online && snap.NetworkID != s.networkID {
		netIDs = append(netIDs, snap.NetworkID)
	}
	verified := false
	for _, nid := range netIDs {
		digest := crypto.TaggedHash(
			crypto.DomainTag(nid, types.CurrentSchemaVersion, "service-auth"),
			[]byte(req.Challenge),
		)
		if crypto.Verify(pub, digest, sig) == nil {
			verified = true
			break
		}
	}
	if !verified {
		writeErr(w, http.StatusUnauthorized, "Schnorr signature verification failed (check network_id / challenge)")
		return
	}

	sess := s.createSession(hex.EncodeToString(pub[:]), false)
	writeJSON(w, http.StatusOK, sess)
}

// handleAuthGuest creates an ephemeral sandbox keypair and performs the exact same
// Schnorr sign + verify flow so desktop visitors can try the wall in one click.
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
	sess := s.createSession(hex.EncodeToString(pub[:]), true)
	writeJSON(w, http.StatusOK, sess)
}

func (s *wallServer) createSession(pubHex string, demo bool) map[string]any {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	token := hex.EncodeToString(raw[:])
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
	cctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if utxos, err := s.client.GetUTXO(cctx, sess.PubKey); err == nil {
		utxoCount = len(utxos)
		for _, u := range utxos {
			balance += u.Value
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pubkey":     sess.PubKey,
		"callsign":   sess.Callsign,
		"demo_key":   sess.DemoKey,
		"balance":    balance,
		"utxo_count": utxoCount,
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
	return fmt.Sprintf("rosaria://pay?to=%s&amount=0.01&memo=%s",
		s.tipPubKey,
		url.QueryEscape(fmt.Sprintf("wall:%d", postID)),
	)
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
	proof, err := s.client.GetTxProof(cctx, txid)
	if err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Sprintf("tx not confirmed on node yet: %v", err))
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.posts {
		if s.posts[i].ID == req.PostID {
			s.posts[i].Gold = true
			s.posts[i].GoldTxID = proof.TxID
			s.posts[i].GoldHeight = proof.BlockHeight
			writeJSON(w, http.StatusOK, map[string]any{
				"post":         s.posts[i],
				"block_height": proof.BlockHeight,
				"block_hash":   proof.BlockHash,
			})
			return
		}
	}
	writeErr(w, http.StatusNotFound, "post not found")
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
	"Звёзды сошлись в корень дерева Меркла: пора отправить 0.01 RSRIA на удачу.",
	"Кто рано запускает ноду, тому достаётся первый блок эпохи.",
	"Пиры в локалке 192.168.x.x уже ищут тебя по UDP :19779.",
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

// validatePayURI ensures our generated boost link conforms to internal/uri rules.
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
	tipPub := flag.String("tip-pubkey", "", "optional 33-byte compressed pubkey hex for VIP tip jar")
	flag.Parse()

	srv, err := newWallServer(*rpcURL, *token, uint32(*netID), *tipPub)
	if err != nil {
		log.Fatalf("init demo_wall: %v", err)
	}
	if err := validatePayURI(srv.buildBoostURI(1)); err != nil {
		log.Fatalf("invalid pay uri: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("Rosaria Wall & Block Oracle running on http://%s (Core API: %s)", *listen, *rpcURL)
	log.Printf("Tip Jar PubKey: %s", srv.tipPubKey)
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
