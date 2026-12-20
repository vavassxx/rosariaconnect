package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/messenger"
)

type rpcReq struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcResp struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// MessengerConfig persists non-secret wallet/node link preferences for the standalone messenger.
type MessengerConfig struct {
	LinkedWallet  bool   `json:"linked_wallet"`
	WalletAddress string `json:"wallet_address,omitempty"`
	RPCURL        string `json:"rpc_url,omitempty"`
	RPCToken      string `json:"rpc_token,omitempty"`
	NetworkID     uint32 `json:"network_id,omitempty"`
}

// MessengerStatus is returned by the "status" RPC method.
type MessengerStatus struct {
	Running       bool     `json:"running"`
	PubKey        string   `json:"pubkey"`
	Addrs         []string `json:"addrs"`
	LinkedWallet  bool     `json:"linked_wallet"`
	WalletAddress string   `json:"wallet_address,omitempty"`
	RPCURL        string   `json:"rpc_url,omitempty"`
	DataDir       string   `json:"data_dir"`
	DaemonPID     int      `json:"daemon_pid"`
	UnreadTotal   int      `json:"unread_total"`
	LastError     string   `json:"last_error,omitempty"`
}

// MessengerDaemon runs messenger.Service behind a Unix domain socket for TUI/GUI/CLI clients.
type MessengerDaemon struct {
	dataDir    string
	sockPath   string
	walletSock string

	mu      sync.Mutex
	cfg     MessengerConfig
	svc     *messenger.Service
	lastErr string

	ctx    context.Context
	cancel context.CancelFunc
	ln     net.Listener
}

func defaultDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "rosaria-messenger")
	}
	return filepath.Join(home, ".rosaria")
}

func NewMessengerDaemon(dataDir, sockPath, walletSock string) (*MessengerDaemon, error) {
	if dataDir == "" {
		dataDir = defaultDataDir()
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	if sockPath == "" {
		sockPath = filepath.Join(dataDir, "messenger.sock")
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &MessengerDaemon{
		dataDir:    dataDir,
		sockPath:   sockPath,
		walletSock: walletSock,
		ctx:        ctx,
		cancel:     cancel,
	}
	d.loadConfig()
	return d, nil
}

func (d *MessengerDaemon) dbPath() string  { return filepath.Join(d.dataDir, "messenger.db") }
func (d *MessengerDaemon) keyPath() string { return filepath.Join(d.dataDir, "messenger.key") }
func (d *MessengerDaemon) cfgPath() string { return filepath.Join(d.dataDir, "messenger-config.json") }
func (d *MessengerDaemon) loadConfig() {
	b, err := os.ReadFile(d.cfgPath())
	if err == nil {
		_ = json.Unmarshal(b, &d.cfg)
	}
}
func (d *MessengerDaemon) saveConfig() {
	b, err := json.MarshalIndent(d.cfg, "", "  ")
	if err == nil {
		_ = os.WriteFile(d.cfgPath(), b, 0o600)
	}
}

func (d *MessengerDaemon) loadOrCreateIdentity() (*secp256k1.PrivateKey, string, error) {
	if b, err := os.ReadFile(d.keyPath()); err == nil {
		raw, err := hex.DecodeString(strings.TrimSpace(string(b)))
		if err == nil && len(raw) == 32 {
			priv := secp256k1.PrivKeyFromBytes(raw)
			if !priv.Key.IsZero() {
				return priv, "", nil
			}
		}
	}
	// Try auto-linking with an already-unlocked local wallet daemon on first start.
	d.mu.Lock()
	hasWalletSock := d.walletSock != ""
	d.mu.Unlock()
	if hasWalletSock {
		if priv, relay, err := d.tryPullWalletBridge(); err == nil && priv != nil {
			return priv, relay, nil
		}
	}
	priv, _, err := crypto.GenerateKey()
	if err != nil {
		return nil, "", err
	}
	_ = os.WriteFile(d.keyPath(), []byte(hex.EncodeToString(priv.Serialize())+"\n"), 0o600)
	return priv, "", nil
}

func (d *MessengerDaemon) tryPullWalletBridge() (*secp256k1.PrivateKey, string, error) {
	var bridge struct {
		NetworkID        uint32 `json:"network_id"`
		WalletAddress    string `json:"wallet_address"`
		MessengerPub     string `json:"messenger_pub"`
		MessengerPrivHex string `json:"messenger_priv_hex"`
		RPCURL           string `json:"rpc_url"`
		RPCToken         string `json:"rpc_token"`
		Relay            string `json:"relay"`
	}
	d.mu.Lock()
	wsock := d.walletSock
	d.mu.Unlock()
	if err := CallDaemon(wsock, "messenger_bridge", nil, &bridge); err != nil {
		return nil, "", err
	}
	raw, err := hex.DecodeString(strings.TrimSpace(bridge.MessengerPrivHex))
	if err != nil || len(raw) != 32 {
		return nil, "", errors.New("invalid messenger key from wallet bridge")
	}
	priv := secp256k1.PrivKeyFromBytes(raw)
	if priv.Key.IsZero() {
		return nil, "", errors.New("zero key from wallet bridge")
	}
	_ = os.WriteFile(d.keyPath(), []byte(hex.EncodeToString(priv.Serialize())+"\n"), 0o600)
	d.mu.Lock()
	d.cfg.LinkedWallet = true
	d.cfg.WalletAddress = bridge.WalletAddress
	d.cfg.RPCURL = bridge.RPCURL
	d.cfg.RPCToken = bridge.RPCToken
	d.cfg.NetworkID = bridge.NetworkID
	d.saveConfig()
	svc := d.svc
	d.mu.Unlock()
	relay := strings.TrimSpace(bridge.Relay)
	if svc != nil && relay != "" {
		_ = svc.Store().AddRelay(relay, "wallet-relay", true)
	}
	return priv, relay, nil
}

func (d *MessengerDaemon) startServiceWithIdentity(priv *secp256k1.PrivateKey) error {
	svc, err := messenger.NewService(d.ctx, messenger.ServiceConfig{
		DBPath:   d.dbPath(),
		Identity: priv,
	})
	if err != nil {
		return err
	}
	d.mu.Lock()
	old := d.svc
	d.svc = svc
	d.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return nil
}

func (d *MessengerDaemon) Start() error {
	priv, relayAddr, err := d.loadOrCreateIdentity()
	if err != nil {
		return err
	}
	if err := d.startServiceWithIdentity(priv); err != nil {
		return err
	}
	if relayAddr != "" {
		d.mu.Lock()
		svc := d.svc
		d.mu.Unlock()
		if svc != nil {
			_ = svc.Store().AddRelay(relayAddr, "wallet-relay", true)
		}
	}
	_ = os.Remove(d.sockPath)
	ln, err := net.Listen("unix", d.sockPath)
	if err != nil {
		_ = d.svc.Close()
		return err
	}
	_ = os.Chmod(d.sockPath, 0o600)
	d.ln = ln

	go d.acceptLoop()
	go d.syncLoop()
	return nil
}

func (d *MessengerDaemon) Close() {
	d.cancel()
	if d.ln != nil {
		_ = d.ln.Close()
	}
	d.mu.Lock()
	svc := d.svc
	d.svc = nil
	d.mu.Unlock()
	if svc != nil {
		_ = svc.Close()
	}
	_ = os.Remove(d.sockPath)
}

func (d *MessengerDaemon) acceptLoop() {
	for {
		conn, err := d.ln.Accept()
		if err != nil {
			if d.ctx.Err() != nil {
				return
			}
			continue
		}
		go d.serveConn(conn)
	}
}

func (d *MessengerDaemon) syncLoop() {
	t := time.NewTicker(8 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-t.C:
			d.mu.Lock()
			svc := d.svc
			d.mu.Unlock()
			if svc == nil {
				continue
			}
			if _, err := svc.SyncRelays(d.ctx); err != nil {
				d.mu.Lock()
				d.lastErr = err.Error()
				d.mu.Unlock()
			} else {
				d.mu.Lock()
				d.lastErr = ""
				d.mu.Unlock()
			}
		}
	}
}

func (d *MessengerDaemon) serveConn(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(conn)
	for sc.Scan() {
		var req rpcReq
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			_ = enc.Encode(rpcResp{OK: false, Error: err.Error()})
			continue
		}
		data, err := d.dispatch(req.Method, req.Params)
		if err != nil {
			_ = enc.Encode(rpcResp{OK: false, Error: err.Error()})
			continue
		}
		raw, _ := json.Marshal(data)
		_ = enc.Encode(rpcResp{OK: true, Data: raw})
	}
}

func (d *MessengerDaemon) status() MessengerStatus {
	d.mu.Lock()
	svc := d.svc
	cfg := d.cfg
	lastErr := d.lastErr
	d.mu.Unlock()

	st := MessengerStatus{
		Running:       svc != nil,
		LinkedWallet:  cfg.LinkedWallet,
		WalletAddress: cfg.WalletAddress,
		RPCURL:        cfg.RPCURL,
		DataDir:       d.dataDir,
		DaemonPID:     os.Getpid(),
		LastError:     lastErr,
	}
	if svc != nil {
		st.PubKey = svc.PubKey()
		st.Addrs = svc.Addrs()
		if chats, err := svc.Store().ListChats(); err == nil {
			for _, c := range chats {
				st.UnreadTotal += c.UnreadCount
			}
		}
	}
	return st
}

func (d *MessengerDaemon) dispatch(method string, raw json.RawMessage) (any, error) {
	d.mu.Lock()
	svc := d.svc
	d.mu.Unlock()
	if svc == nil && method != "status" && method != "shutdown" {
		return nil, errors.New("messenger service unavailable")
	}

	switch method {
	case "status":
		return d.status(), nil

	case "link_wallet":
		var p struct {
			WalletSock string `json:"wallet_sock"`
		}
		_ = json.Unmarshal(raw, &p)
		if p.WalletSock != "" {
			d.mu.Lock()
			d.walletSock = p.WalletSock
			d.mu.Unlock()
		}
		priv, relayAddr, err := d.tryPullWalletBridge()
		if err != nil {
			return nil, fmt.Errorf("wallet bridge failed (unlock rosaria-tui first): %w", err)
		}
		if err := d.startServiceWithIdentity(priv); err != nil {
			return nil, err
		}
		if relayAddr != "" {
			d.mu.Lock()
			cur := d.svc
			d.mu.Unlock()
			if cur != nil {
				_ = cur.Store().AddRelay(relayAddr, "wallet-relay", true)
			}
		}
		return d.status(), nil

	case "list_contacts":
		list, err := svc.Store().ListContacts()
		if list == nil {
			list = []messenger.Contact{}
		}
		return list, err

	case "upsert_contact":
		var c messenger.Contact
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, err
		}
		if _, err := crypto.ParsePubKeyHex(c.PubKey); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, svc.Store().UpsertContact(c)

	case "delete_contact":
		var p struct {
			PubKey string `json:"pubkey"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, svc.Store().DeleteContact(p.PubKey)

	case "list_chats":
		list, err := svc.Store().ListChats()
		if list == nil {
			list = []messenger.Chat{}
		}
		return list, err

	case "open_direct":
		var p struct {
			PeerPub string `json:"peer_pub"`
			Alias   string `json:"alias"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return svc.OpenDirectChat(p.PeerPub, p.Alias)

	case "create_group":
		var p struct {
			Title   string   `json:"title"`
			Members []string `json:"members"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return svc.CreateGroupChat(p.Title, p.Members)

	case "mark_read":
		var p struct {
			ChatID string `json:"chat_id"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, svc.Store().MarkChatRead(p.ChatID)

	case "delete_chat":
		var p struct {
			ChatID string `json:"chat_id"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, svc.Store().DeleteChat(p.ChatID)

	case "list_messages":
		var p struct {
			ChatID string `json:"chat_id"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		list, err := svc.Store().ListMessages(p.ChatID, p.Limit)
		if list == nil {
			list = []messenger.StoredMessage{}
		}
		return list, err

	case "send_text":
		var p struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(d.ctx, 15*time.Second)
		defer cancel()
		return svc.SendText(ctx, p.ChatID, p.Text)

	case "send_attachment":
		var p struct {
			ChatID   string `json:"chat_id"`
			Filename string `json:"filename"`
			MimeType string `json:"mime_type"`
			DataB64  string `json:"data_b64"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		data, err := base64.StdEncoding.DecodeString(p.DataB64)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(d.ctx, 20*time.Second)
		defer cancel()
		return svc.SendAttachment(ctx, p.ChatID, p.Filename, p.MimeType, data)

	case "list_relays":
		list, err := svc.Store().ListRelays()
		if list == nil {
			list = []messenger.RelayEntry{}
		}
		return list, err

	case "add_relay":
		var p struct {
			Maddr     string `json:"maddr"`
			Label     string `json:"label"`
			IsDefault bool   `json:"is_default"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, svc.Store().AddRelay(p.Maddr, p.Label, p.IsDefault)

	case "remove_relay":
		var p struct {
			Maddr string `json:"maddr"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, svc.Store().RemoveRelay(p.Maddr)

	case "sync_relays":
		ctx, cancel := context.WithTimeout(d.ctx, 15*time.Second)
		defer cancel()
		n, err := svc.SyncRelays(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]int{"fetched": n}, nil

	case "shutdown":
		go func() {
			time.Sleep(50 * time.Millisecond)
			d.Close()
		}()
		return map[string]bool{"shutting_down": true}, nil

	default:
		return nil, fmt.Errorf("unknown method %q", method)
	}
}

// CallDaemon executes one JSON-over-Unix-socket RPC call against a local daemon socket.
func CallDaemon(sockPath, method string, params any, out any) error {
	conn, err := net.DialTimeout("unix", sockPath, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))

	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		raw = b
	}
	if err := json.NewEncoder(conn).Encode(rpcReq{Method: method, Params: raw}); err != nil {
		return err
	}
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return err
		}
		return errors.New("daemon closed connection")
	}
	var resp rpcResp
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	if out != nil && len(resp.Data) > 0 {
		return json.Unmarshal(resp.Data, out)
	}
	return nil
}
