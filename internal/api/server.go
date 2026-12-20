// Package api implements the versioned RosariaConnect Module Connector API (v1)
// over HTTP JSON-RPC 2.0 and WebSocket (supporting both TCP and Unix domain sockets).
package api

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/p2p"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
)

const APIVersion = "v1"

// Config configures the Core API server.
type Config struct {
	ListenAddr string // e.g. "127.0.0.1:19778" or "unix:///tmp/rosaria.sock"
	AuthToken  string // required when binding non-loopback TCP addresses
	NetworkID  uint32
	AllowWrite bool // controls SubmitTransaction permission
}

// RPCRequest is a JSON-RPC 2.0 request envelope.
type RPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// RPCResponse is a JSON-RPC 2.0 response envelope.
type RPCResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *RPCError `json:"error,omitempty"`
}

// RPCError describes a JSON-RPC 2.0 error.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Event is pushed over WebSocket for SubscribeBlocks and SubscribeServiceEvents.
type Event struct {
	Type    string `json:"type"` // "block" or "service_event"
	Height  uint64 `json:"height"`
	Hash    string `json:"hash"`
	Payload any    `json:"payload,omitempty"`
}

// Server serves Core API methods without exposing wallet private keys.
type Server struct {
	cfg       Config
	store     *storage.Store
	pool      *mempool.Pool
	node      *p2p.Node
	srv       *http.Server
	ln        net.Listener
	upgrader  websocket.Upgrader
	startedAt time.Time

	subMu  sync.Mutex
	closed bool
	subs   map[*wsClient]struct{}
}

type wsClient struct {
	conn    *websocket.Conn
	topic   string
	writeMu sync.Mutex
}

// NewServer creates a Core API server. Non-loopback TCP binds require AuthToken.
func NewServer(cfg Config, store *storage.Store, pool *mempool.Pool, node *p2p.Node) (*Server, error) {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:19778"
	}
	if !strings.HasPrefix(cfg.ListenAddr, "unix://") && !isLoopbackAddr(cfg.ListenAddr) && cfg.AuthToken == "" {
		return nil, errors.New("api: non-loopback listen address requires AuthToken")
	}
	s := &Server{
		cfg:       cfg,
		store:     store,
		pool:      pool,
		node:      node,
		startedAt: time.Now(),
		subs:      make(map[*wsClient]struct{}),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				if cfg.AuthToken != "" {
					return true
				}
				orig := strings.TrimSpace(r.Header.Get("Origin"))
				if orig == "" {
					return true
				}
				u, err := url.Parse(orig)
				if err != nil {
					return false
				}
				host := u.Hostname()
				return host == "localhost" || host == "127.0.0.1" || host == "::1"
			},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/rpc", s.authMiddleware(s.handleRPC))
	mux.HandleFunc("/v1/ws", s.authMiddleware(s.handleWS))
	mux.HandleFunc("/metrics", s.authMiddleware(s.handleMetrics))
	s.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s, nil
}

// Start begins listening on TCP or Unix socket.
func (s *Server) Start() error {
	var ln net.Listener
	var err error
	if strings.HasPrefix(s.cfg.ListenAddr, "unix://") {
		sockPath := strings.TrimPrefix(s.cfg.ListenAddr, "unix://")
		_ = os.Remove(sockPath)
		ln, err = net.Listen("unix", sockPath)
		if err == nil {
			if chmodErr := os.Chmod(sockPath, 0o600); chmodErr != nil {
				_ = ln.Close()
				return chmodErr
			}
		}
	} else {
		ln, err = net.Listen("tcp", s.cfg.ListenAddr)
	}
	if err != nil {
		return err
	}
	s.ln = ln
	go func() { _ = s.srv.Serve(ln) }()
	return nil
}

// Addr returns the bound listener address.
func (s *Server) Addr() string {
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// SubscriberCount returns the number of active WebSocket subscribers.
func (s *Server) SubscriberCount() int {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	return len(s.subs)
}

// Close gracefully shuts down the server and closes active WebSocket subscribers.
func (s *Server) Close(ctx context.Context) error {
	var shutdownErr error
	if s.srv != nil {
		shutdownErr = s.srv.Shutdown(ctx)
	}
	s.subMu.Lock()
	s.closed = true
	for cl := range s.subs {
		_ = cl.conn.Close()
		delete(s.subs, cl)
	}
	s.subMu.Unlock()
	return shutdownErr
}

// PublishBlock notifies WebSocket subscribers of a newly connected block and its service events.
func (s *Server) PublishBlock(blk *types.Block) {
	bh := blk.Header.Hash()
	hHex := hex.EncodeToString(bh[:])
	s.broadcastEvent("blocks", Event{
		Type:   "block",
		Height: blk.Header.Height,
		Hash:   hHex,
	})
	for i := range blk.Transactions {
		tx := &blk.Transactions[i]
		if tx.Type == types.TxTypeServiceAnnouncement || tx.Type == types.TxTypeServiceUpdate {
			txid := tx.TxID()
			s.broadcastEvent("services", Event{
				Type:   "service_event",
				Height: blk.Header.Height,
				Hash:   hHex,
				Payload: map[string]any{
					"txid": hex.EncodeToString(txid[:]),
					"type": tx.Type,
				},
			})
		}
	}
}

func (s *Server) broadcastEvent(topic string, ev Event) {
	data, err := json.Marshal(ev)
	if err != nil {
		return
	}
	s.subMu.Lock()
	targets := make([]*wsClient, 0, len(s.subs))
	for cl := range s.subs {
		if cl.topic == "all" || cl.topic == topic {
			targets = append(targets, cl)
		}
	}
	s.subMu.Unlock()

	for _, cl := range targets {
		go func(c *wsClient) {
			c.writeMu.Lock()
			_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			err := c.conn.WriteMessage(websocket.TextMessage, data)
			c.writeMu.Unlock()
			if err != nil {
				_ = c.conn.Close()
				s.subMu.Lock()
				delete(s.subs, c)
				s.subMu.Unlock()
			}
		}(cl)
	}
}

func (s *Server) authMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.AuthToken != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.AuthToken)) != 1 {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		next(w, r)
	}
}

const maxWSSubscribers = 256

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	s.subMu.Lock()
	atLimit := s.closed || len(s.subs) >= maxWSSubscribers
	s.subMu.Unlock()
	if atLimit {
		http.Error(w, "too many websocket subscribers", http.StatusServiceUnavailable)
		return
	}
	topic := r.URL.Query().Get("topic")
	if topic != "blocks" && topic != "services" {
		topic = "all"
	}
	c, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(4096)
	cl := &wsClient{conn: c, topic: topic}
	s.subMu.Lock()
	if s.closed || len(s.subs) >= maxWSSubscribers {
		s.subMu.Unlock()
		_ = c.Close()
		return
	}
	s.subs[cl] = struct{}{}
	s.subMu.Unlock()

	go func() {
		defer func() {
			s.subMu.Lock()
			delete(s.subs, cl)
			s.subMu.Unlock()
			_ = c.Close()
		}()
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}()
}

func (s *Server) handleRPC(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if !strings.HasPrefix(ct, "application/json") {
		http.Error(w, "unsupported media type: application/json required", http.StatusUnsupportedMediaType)
		return
	}
	var req RPCRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024*1024)).Decode(&req); err != nil {
		writeRPCError(w, nil, -32700, "invalid json")
		return
	}

	res, rpcErr := s.dispatch(req.Method, req.Params)
	w.Header().Set("Content-Type", "application/json")
	if rpcErr != nil {
		_ = json.NewEncoder(w).Encode(RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr})
		return
	}
	_ = json.NewEncoder(w).Encode(RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: res})
}

func writeRPCError(w http.ResponseWriter, id any, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(RPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &RPCError{Code: code, Message: msg},
	})
}

func (s *Server) dispatch(method string, params json.RawMessage) (any, *RPCError) {
	switch method {
	case "GetNetworkInfo":
		h, hash := s.store.Tip()
		state := s.store.StateHash()
		peers := 0
		var p2pAddrs []string
		if s.node != nil {
			peers = s.node.Metrics().PeersCount
			p2pAddrs = s.node.Addrs()
		}
		return map[string]any{
			"api_version":    APIVersion,
			"schema_version": types.CurrentSchemaVersion,
			"network_id":     s.cfg.NetworkID,
			"tip_height":     h,
			"tip_hash":       hex.EncodeToString(hash[:]),
			"state_hash":     hex.EncodeToString(state[:]),
			"utxo_count":     s.store.UTXOCount(),
			"peers_count":    peers,
			"p2p_addrs":      p2pAddrs,
		}, nil

	case "GetBlockHeader":
		var p struct {
			Height *uint64 `json:"height"`
			Hash   string  `json:"hash"`
		}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &RPCError{Code: -32602, Message: err.Error()}
			}
		}
		var hdr types.BlockHeader
		var err error
		if p.Hash != "" {
			rawH, decErr := hex.DecodeString(p.Hash)
			if decErr != nil || len(rawH) != 32 {
				return nil, &RPCError{Code: -32602, Message: "invalid 32-byte block hash"}
			}
			var h types.Hash
			copy(h[:], rawH)
			hdr, err = s.store.GetHeaderByHash(h)
		} else if p.Height != nil {
			hdr, err = s.store.GetHeaderByHeight(*p.Height)
		} else {
			tipH, _ := s.store.Tip()
			hdr, err = s.store.GetHeaderByHeight(tipH)
		}
		if err != nil {
			return nil, &RPCError{Code: -32004, Message: err.Error()}
		}
		bh := hdr.Hash()
		return map[string]any{
			"hash":          hex.EncodeToString(bh[:]),
			"height":        hdr.Height,
			"previous_hash": hex.EncodeToString(hdr.PreviousHash[:]),
			"merkle_root":   hex.EncodeToString(hdr.MerkleRoot[:]),
			"timestamp":     hdr.Timestamp,
			"bits":          hdr.Bits,
			"nonce":         hdr.Nonce,
			"raw_hex":       hex.EncodeToString(hdr.MarshalCanonical()),
		}, nil

	case "GetBlock":
		var p struct {
			Height *uint64 `json:"height"`
			Hash   string  `json:"hash"`
		}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &RPCError{Code: -32602, Message: err.Error()}
			}
		}
		var blk types.Block
		var err error
		if p.Hash != "" {
			rawH, decErr := hex.DecodeString(p.Hash)
			if decErr != nil || len(rawH) != 32 {
				return nil, &RPCError{Code: -32602, Message: "invalid 32-byte block hash"}
			}
			var h types.Hash
			copy(h[:], rawH)
			blk, err = s.store.GetBlockByHash(h)
		} else if p.Height != nil {
			blk, err = s.store.GetBlockByHeight(*p.Height)
		} else {
			tipH, _ := s.store.Tip()
			blk, err = s.store.GetBlockByHeight(tipH)
		}
		if err != nil {
			return nil, &RPCError{Code: -32004, Message: err.Error()}
		}
		bh := blk.Header.Hash()
		if method == "GetBlockHeader" {
			return map[string]any{
				"hash":          hex.EncodeToString(bh[:]),
				"height":        blk.Header.Height,
				"previous_hash": hex.EncodeToString(blk.Header.PreviousHash[:]),
				"merkle_root":   hex.EncodeToString(blk.Header.MerkleRoot[:]),
				"timestamp":     blk.Header.Timestamp,
				"bits":          fmt.Sprintf("0x%08x", blk.Header.Bits),
				"nonce":         blk.Header.Nonce,
			}, nil
		}
		return map[string]any{
			"hash":      hex.EncodeToString(bh[:]),
			"height":    blk.Header.Height,
			"tx_count":  len(blk.Transactions),
			"block_hex": hex.EncodeToString(blk.MarshalCanonical()),
		}, nil

	case "GetTransaction":
		var p struct {
			TxID string `json:"txid"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: -32602, Message: err.Error()}
		}
		rawID, err := hex.DecodeString(p.TxID)
		if err != nil || len(rawID) != 32 {
			return nil, &RPCError{Code: -32602, Message: "invalid 32-byte txid"}
		}
		var target types.Hash
		copy(target[:], rawID)
		tipH, _ := s.store.Tip()
		for h := uint64(0); h <= tipH; h++ {
			blk, err := s.store.GetBlockByHeight(h)
			if err != nil {
				continue
			}
			for i := range blk.Transactions {
				if blk.Transactions[i].TxID() == target {
					return map[string]any{
						"txid":          p.TxID,
						"block_height":  h,
						"confirmations": tipH - h + 1,
						"tx_hex":        hex.EncodeToString(blk.Transactions[i].MarshalCanonical()),
					}, nil
				}
			}
		}
		return nil, &RPCError{Code: -32004, Message: "transaction not found"}

	case "SubmitTransaction":
		if !s.cfg.AllowWrite {
			return nil, &RPCError{Code: -32001, Message: "write permission disabled"}
		}
		var p struct {
			TxHex string `json:"tx_hex"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: -32602, Message: err.Error()}
		}
		raw, err := hex.DecodeString(strings.TrimSpace(p.TxHex))
		if err != nil {
			return nil, &RPCError{Code: -32602, Message: "invalid tx_hex"}
		}
		var tx types.Tx
		if err := tx.UnmarshalCanonical(raw); err != nil {
			return nil, &RPCError{Code: -32602, Message: err.Error()}
		}
		if err := s.pool.Add(&tx, s.store); err != nil {
			return nil, &RPCError{Code: -32002, Message: err.Error()}
		}
		if s.node != nil {
			s.node.BroadcastTx(&tx)
		}
		txid := tx.TxID()
		return map[string]any{
			"txid": hex.EncodeToString(txid[:]),
		}, nil

	case "GetUTXO":
		var p struct {
			PubKey string `json:"pubkey"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: -32602, Message: err.Error()}
		}
		pub, err := crypto.ParsePubKeyHex(p.PubKey)
		if err != nil {
			return nil, &RPCError{Code: -32602, Message: err.Error()}
		}
		list := s.store.ListUTXOsForPubKey(pub)
		out := make([]map[string]any, 0, len(list))
		for _, u := range list {
			item := map[string]any{
				"txid":        hex.EncodeToString(u.OutPoint.TxID[:]),
				"vout":        u.OutPoint.Vout,
				"value":       u.Entry.Value,
				"height":      u.Entry.Height,
				"is_coinbase": u.Entry.IsCoinbase,
			}
			if u.Entry.AssetID != (types.Hash{}) {
				item["asset_id"] = hex.EncodeToString(u.Entry.AssetID[:])
			}
			out = append(out, item)
		}
		return map[string]any{"utxos": out}, nil

	case "GetAsset":
		var p struct {
			AssetID string `json:"asset_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: -32602, Message: err.Error()}
		}
		rawID, err := hex.DecodeString(strings.TrimSpace(p.AssetID))
		if err != nil || len(rawID) != 32 {
			return nil, &RPCError{Code: -32602, Message: "invalid 32-byte asset_id"}
		}
		var id types.Hash
		copy(id[:], rawID)
		rec, ok := s.store.GetAsset(id)
		if !ok {
			return nil, &RPCError{Code: -32004, Message: "asset not found"}
		}
		return assetRecordToMap(rec), nil

	case "ListAssets":
		list := s.store.ListAssets()
		out := make([]map[string]any, 0, len(list))
		for _, rec := range list {
			out = append(out, assetRecordToMap(rec))
		}
		return map[string]any{"assets": out}, nil

	case "EstimateFee":
		var p struct {
			TargetWeight uint64 `json:"target_weight"`
		}
		if len(params) > 0 {
			_ = json.Unmarshal(params, &p)
		}
		if p.TargetWeight == 0 {
			p.TargetWeight = 350
		}
		return map[string]any{
			"fee":                s.pool.EstimateFee(p.TargetWeight, weight.MinBlockWeight),
			"min_fee_per_weight": s.pool.MinRelayFeePerWeight(),
			"fee_per_weight":     s.pool.EstimateFeeRate(weight.MinBlockWeight),
		}, nil

	case "GetPeerInfo":
		if s.node == nil {
			return p2p.Metrics{}, nil
		}
		return s.node.Metrics(), nil

	case "GetHeaders":
		var p struct {
			FromHeight uint64 `json:"from_height"`
			Limit      uint32 `json:"limit"`
		}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &p); err != nil {
				return nil, &RPCError{Code: -32602, Message: err.Error()}
			}
		}
		if p.Limit == 0 || p.Limit > 128 {
			p.Limit = 128
		}
		tipH, _ := s.store.Tip()
		var headers []string
		for i := uint32(0); i < p.Limit; i++ {
			h := p.FromHeight + uint64(i)
			if h < p.FromHeight || h > tipH {
				break
			}
			hdr, err := s.store.GetHeaderByHeight(h)
			if err != nil {
				break
			}
			headers = append(headers, hex.EncodeToString(hdr.MarshalCanonical()))
		}
		return map[string]any{"headers": headers}, nil

	case "GetTxProof":
		var p struct {
			TxID string `json:"txid"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RPCError{Code: -32602, Message: err.Error()}
		}
		rawID, err := hex.DecodeString(p.TxID)
		if err != nil || len(rawID) != 32 {
			return nil, &RPCError{Code: -32602, Message: "invalid 32-byte txid"}
		}
		var target types.Hash
		copy(target[:], rawID)
		tipH, _ := s.store.Tip()
		for h := uint64(0); h <= tipH; h++ {
			blk, err := s.store.GetBlockByHeight(h)
			if err != nil {
				continue
			}
			txids := make([]types.Hash, len(blk.Transactions))
			foundIdx := -1
			for i := range blk.Transactions {
				txids[i] = blk.Transactions[i].TxID()
				if txids[i] == target {
					foundIdx = i
				}
			}
			if foundIdx < 0 {
				continue
			}
			proof, err := types.BuildMerkleProof(blk.Header.NetworkID, blk.Header.Version, txids, foundIdx)
			if err != nil {
				return nil, &RPCError{Code: -32000, Message: err.Error()}
			}
			sibs := make([]string, len(proof.Siblings))
			for i, sHash := range proof.Siblings {
				sibs[i] = hex.EncodeToString(sHash[:])
			}
			bh := blk.Header.Hash()
			return map[string]any{
				"block_height":    h,
				"block_hash":      hex.EncodeToString(bh[:]),
				"header_hex":      hex.EncodeToString(blk.Header.MarshalCanonical()),
				"txid":            p.TxID,
				"siblings":        sibs,
				"sibling_on_left": proof.SiblingOnL,
			}, nil
		}
		return nil, &RPCError{Code: -32004, Message: "transaction not found"}

	default:
		return nil, &RPCError{Code: -32601, Message: "method not found"}
	}
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tipH, _ := s.store.Tip()
	var bits uint32
	if blk, err := s.store.GetBlockByHeight(tipH); err == nil {
		bits = blk.Header.Bits
	}
	utxoCount := s.store.UTXOCount()
	var mempoolSize int
	if s.pool != nil {
		mempoolSize = s.pool.Len()
	}
	var peersCount, bannedPeers int
	var blocksRx, txsRx uint64
	if s.node != nil {
		m := s.node.Metrics()
		peersCount = m.PeersCount
		bannedPeers = m.BannedPeers
		blocksRx = m.BlocksReceived
		txsRx = m.TxsReceived
	}
	powHashes, powDurNs := pow.TelemetrySnapshot()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	uptime := time.Since(s.startedAt)

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "# HELP rosaria_chain_height Current tip block height\n# TYPE rosaria_chain_height gauge\nrosaria_chain_height %d\n", tipH)
	fmt.Fprintf(w, "# HELP rosaria_chain_bits Current tip compact difficulty target\n# TYPE rosaria_chain_bits gauge\nrosaria_chain_bits %d\n", bits)
	fmt.Fprintf(w, "# HELP rosaria_utxo_count Current unspent transaction outputs\n# TYPE rosaria_utxo_count gauge\nrosaria_utxo_count %d\n", utxoCount)
	fmt.Fprintf(w, "# HELP rosaria_mempool_size Current transactions in mempool\n# TYPE rosaria_mempool_size gauge\nrosaria_mempool_size %d\n", mempoolSize)
	fmt.Fprintf(w, "# HELP rosaria_p2p_peers Connected libp2p peers\n# TYPE rosaria_p2p_peers gauge\nrosaria_p2p_peers %d\n", peersCount)
	fmt.Fprintf(w, "# HELP rosaria_p2p_banned_peers Currently banned peers\n# TYPE rosaria_p2p_banned_peers gauge\nrosaria_p2p_banned_peers %d\n", bannedPeers)
	fmt.Fprintf(w, "# HELP rosaria_p2p_blocks_received_total Total blocks received over P2P\n# TYPE rosaria_p2p_blocks_received_total counter\nrosaria_p2p_blocks_received_total %d\n", blocksRx)
	fmt.Fprintf(w, "# HELP rosaria_p2p_txs_received_total Total transactions received over P2P\n# TYPE rosaria_p2p_txs_received_total counter\nrosaria_p2p_txs_received_total %d\n", txsRx)
	fmt.Fprintf(w, "# HELP rosaria_pow_hashes_total Cumulative PoW hash evaluations\n# TYPE rosaria_pow_hashes_total counter\nrosaria_pow_hashes_total %d\n", powHashes)
	fmt.Fprintf(w, "# HELP rosaria_pow_hash_duration_seconds_total Cumulative CPU time spent in PoW hashing\n# TYPE rosaria_pow_hash_duration_seconds_total counter\nrosaria_pow_hash_duration_seconds_total %d.%09d\n", powDurNs/1_000_000_000, powDurNs%1_000_000_000)
	fmt.Fprintf(w, "# HELP rosaria_process_resident_memory_bytes Go runtime memory obtained from OS\n# TYPE rosaria_process_resident_memory_bytes gauge\nrosaria_process_resident_memory_bytes %d\n", ms.Sys)
	fmt.Fprintf(w, "# HELP rosaria_process_goroutines Current number of goroutines\n# TYPE rosaria_process_goroutines gauge\nrosaria_process_goroutines %d\n", runtime.NumGoroutine())
	fmt.Fprintf(w, "# HELP rosaria_uptime_seconds Node API uptime in seconds\n# TYPE rosaria_uptime_seconds counter\nrosaria_uptime_seconds %d.%03d\n", uptime/time.Second, (uptime%time.Second)/time.Millisecond)
}

func assetRecordToMap(r ledger.AssetRecord) map[string]any {
	m := map[string]any{
		"asset_id":       hex.EncodeToString(r.AssetID[:]),
		"creator_pub":    hex.EncodeToString(r.CreatorPubKey[:]),
		"issuer_pub":     hex.EncodeToString(r.IssuerPubKey[:]),
		"name":           r.Name,
		"symbol":         r.Symbol,
		"decimals":       r.Decimals,
		"supply":         r.Supply,
		"max_supply":     r.MaxSupply,
		"auth_active":    r.AuthActive,
		"created_height": r.CreatedHeight,
	}
	if len(r.MetadataHash) > 0 {
		m["metadata_hash"] = hex.EncodeToString(r.MetadataHash)
	}
	return m
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
