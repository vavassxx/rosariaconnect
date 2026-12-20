package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/discovery"
	"github.com/vavassxx/rosariaconnect/internal/economics"
	"github.com/vavassxx/rosariaconnect/internal/messenger"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/uri"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
	"github.com/vavassxx/rosariaconnect/internal/weight"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

// DaemonConfig stores persistent non-secret TUI/daemon preferences.
type DaemonConfig struct {
	RPCURL        string   `json:"rpc_url"`
	RPCToken      string   `json:"rpc_token"`
	Relay         string   `json:"relay"`
	ProMode       bool     `json:"pro_mode"`
	NetworkID     uint32   `json:"network_id"`
	TrackedAssets []string `json:"tracked_assets,omitempty"`
}

// TokenBalanceView represents a tracked RNA token and its live wallet balance.
type TokenBalanceView struct {
	AssetID          string `json:"asset_id"`
	Name             string `json:"name"`
	Symbol           string `json:"symbol"`
	Decimals         uint32 `json:"decimals"`
	Balance          uint64 `json:"balance"`
	FormattedBalance string `json:"formatted_balance"`
	Supply           uint64 `json:"supply"`
	MaxSupply        uint64 `json:"max_supply"`
	AuthActive       bool   `json:"auth_active"`
}

// Notification represents a persistent in-app and OS alert.
type Notification struct {
	ID     uint64 `json:"id"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	Time   string `json:"time"`
	Unread bool   `json:"unread"`
}

// ChatItem represents a decrypted E2EE message in the daemon inbox.
type ChatItem struct {
	MsgID      string `json:"msg_id"`
	SenderPub  string `json:"sender_pub"`
	Text       string `json:"text"`
	ReceivedAt int64  `json:"received_at"`
}

// StatusView is the snapshot returned to the TUI client.
type StatusView struct {
	HasWallet     bool   `json:"has_wallet"`
	Unlocked      bool   `json:"unlocked"`
	NetworkID     uint32 `json:"network_id"`
	Address       string `json:"address"`
	MessengerPub  string `json:"messenger_pub"`
	Balance       uint64 `json:"balance"`
	UTXOCount     int    `json:"utxo_count"`
	TipHeight     uint64 `json:"tip_height"`
	AutoMine      bool   `json:"auto_mine"`
	ProMode       bool   `json:"pro_mode"`
	RPCURL        string `json:"rpc_url"`
	RPCToken      string `json:"rpc_token"`
	Relay         string `json:"relay"`
	DataDir       string `json:"data_dir"`
	UnreadAlerts  int    `json:"unread_alerts"`
	DaemonPID     int    `json:"daemon_pid"`
	UptimeSeconds int64  `json:"uptime_seconds"`
	LastError     string `json:"last_error,omitempty"`
}

type rpcReq struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcResp struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Daemon runs wallet, sync, mining, E2EE polling, and OS notifications in the background.
type Daemon struct {
	dataDir   string
	sockPath  string
	startedAt time.Time

	mu        sync.Mutex
	cfg       DaemonConfig
	w         *wallet.Wallet
	pass      string
	tipHeight uint64
	autoMine  bool
	lastErr   string
	nextNotif uint64
	alerts    []Notification
	inbox     []ChatItem

	ctx    context.Context
	cancel context.CancelFunc
	ln     net.Listener
}

func defaultDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "rosaria-tui")
	}
	return filepath.Join(home, ".rosaria")
}

// NewDaemon initializes a Daemon in dataDir listening on sockPath.
func NewDaemon(dataDir, sockPath string) (*Daemon, error) {
	if dataDir == "" {
		dataDir = defaultDataDir()
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	if sockPath == "" {
		sockPath = filepath.Join(dataDir, "tui-daemon.sock")
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemon{
		dataDir:   dataDir,
		sockPath:  sockPath,
		startedAt: time.Now(),
		cfg: DaemonConfig{
			RPCURL:    "http://127.0.0.1:19778",
			NetworkID: types.NetworkTestnet,
		},
		ctx:    ctx,
		cancel: cancel,
	}
	d.loadConfig()
	return d, nil
}

func (d *Daemon) walletPath() string { return filepath.Join(d.dataDir, "wallet.json") }
func (d *Daemon) configPath() string { return filepath.Join(d.dataDir, "tui-config.json") }
func (d *Daemon) pidPath() string    { return filepath.Join(d.dataDir, "tui-daemon.pid") }
func (d *Daemon) dbPath(netID uint32) string {
	var name string
	switch netID {
	case types.NetworkMainnet:
		name = "chain_mainnet.db"
	case types.NetworkTestnet:
		name = "chain_devnet.db"
	default:
		name = "chain_regtest.db"
	}
	return filepath.Join(d.dataDir, name)
}

func (d *Daemon) loadConfig() {
	b, err := os.ReadFile(d.configPath())
	if err != nil {
		return
	}
	var c DaemonConfig
	if json.Unmarshal(b, &c) == nil {
		if c.NetworkID == 0 {
			c.NetworkID = types.NetworkTestnet
		}
		d.cfg = c
	}
}

func (d *Daemon) saveConfig() {
	b, err := json.MarshalIndent(d.cfg, "", "  ")
	if err == nil {
		_ = os.WriteFile(d.configPath(), b, 0600)
	}
}

func (d *Daemon) pushAlert(title, body string) {
	d.mu.Lock()
	d.nextNotif++
	n := Notification{
		ID:     d.nextNotif,
		Title:  title,
		Body:   body,
		Time:   time.Now().Format("15:04:05"),
		Unread: true,
	}
	d.alerts = append([]Notification{n}, d.alerts...)
	if len(d.alerts) > 50 {
		d.alerts = d.alerts[:50]
	}
	d.mu.Unlock()
	sendOSNotification(title, body)
}

// Start opens the Unix socket listener and starts background workers.
func (d *Daemon) Start() error {
	_ = os.Remove(d.sockPath)
	ln, err := net.Listen("unix", d.sockPath)
	if err != nil {
		return err
	}
	_ = os.Chmod(d.sockPath, 0600)
	_ = os.WriteFile(d.pidPath(), []byte(fmt.Sprintf("%d\n", os.Getpid())), 0600)
	d.ln = ln

	go d.acceptLoop()
	go d.backgroundLoop()
	return nil
}

// Wait blocks until the daemon is shut down.
func (d *Daemon) Wait() {
	<-d.ctx.Done()
}

// Close gracefully stops the daemon and removes socket/pid files.
func (d *Daemon) Close() {
	d.cancel()
	if d.ln != nil {
		_ = d.ln.Close()
	}
	_ = os.Remove(d.sockPath)
	_ = os.Remove(d.pidPath())
}

func (d *Daemon) acceptLoop() {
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

func (d *Daemon) serveConn(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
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

func (d *Daemon) backgroundLoop() {
	syncTicker := time.NewTicker(12 * time.Second)
	defer syncTicker.Stop()
	for {
		select {
		case <-d.ctx.Done():
			return
		case <-syncTicker.C:
			d.mu.Lock()
			unlocked := d.w != nil
			relay := d.cfg.Relay
			mine := d.autoMine
			d.mu.Unlock()
			if !unlocked {
				continue
			}
			if _, err := d.syncLocal(); err != nil {
				d.setErr(err.Error())
			}
			if relay != "" {
				if _, err := d.fetchChat(); err != nil {
					d.setErr(err.Error())
				}
			}
			if mine {
				if _, err := d.mineOnce(); err != nil {
					d.setErr(err.Error())
				}
			}
		}
	}
}

func (d *Daemon) setErr(msg string) {
	d.mu.Lock()
	d.lastErr = msg
	d.mu.Unlock()
}

func (d *Daemon) dispatch(method string, raw json.RawMessage) (any, error) {
	switch method {
	case "status":
		return d.status(), nil
	case "gen_seed":
		return wallet.NewSeed()
	case "create_wallet":
		var p struct {
			Seed   string `json:"seed"`
			Pass   string `json:"pass"`
			Devnet bool   `json:"devnet"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		netID := uint32(types.NetworkRegtest)
		if p.Devnet {
			netID = types.NetworkTestnet
		}
		w, err := wallet.New(p.Seed, netID)
		if err != nil {
			return nil, err
		}
		backup, err := w.ExportBackup(p.Pass)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(d.walletPath(), backup, 0600); err != nil {
			return nil, err
		}
		d.mu.Lock()
		d.w = w
		d.pass = p.Pass
		d.cfg.NetworkID = netID
		d.lastErr = ""
		d.saveConfig()
		d.mu.Unlock()
		d.pushAlert("Wallet Ready", "Encrypted wallet created/restored")
		return d.status(), nil

	case "unlock":
		var p struct {
			Pass string `json:"pass"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		backup, err := os.ReadFile(d.walletPath())
		if err != nil {
			return nil, err
		}
		w, err := wallet.RestoreBackup(backup, p.Pass)
		if err != nil {
			return nil, err
		}
		d.mu.Lock()
		d.w = w
		d.pass = p.Pass
		d.cfg.NetworkID = w.Summary().NetworkID
		d.lastErr = ""
		d.saveConfig()
		d.mu.Unlock()
		return d.status(), nil

	case "lock":
		d.mu.Lock()
		d.w = nil
		d.pass = ""
		d.autoMine = false
		d.mu.Unlock()
		return d.status(), nil

	case "sync":
		return d.syncLocal()

	case "estimate_fee":
		var p struct {
			Kind   string `json:"kind"` // "transfer" (default) or "burn"
			To     string `json:"to"`
			Amount uint64 `json:"amount"`
			Memo   string `json:"memo"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.estimateFee(p.Kind, p.To, p.Amount, p.Memo)

	case "discover_nodes":
		var p struct {
			TimeoutMs int `json:"timeout_ms"`
		}
		_ = json.Unmarshal(raw, &p)
		if p.TimeoutMs <= 0 || p.TimeoutMs > 10000 {
			p.TimeoutMs = 2500
		}
		d.mu.Lock()
		netID := d.cfg.NetworkID
		if d.w != nil {
			netID = d.w.Summary().NetworkID
		}
		d.mu.Unlock()
		ctx, cancel := context.WithTimeout(d.ctx, time.Duration(p.TimeoutMs)*time.Millisecond)
		defer cancel()
		return discovery.DiscoverAll(ctx, netID, discovery.LANProvider{}), nil

	case "sign_challenge":
		var p struct {
			Challenge string `json:"challenge"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		w, _, _, err := d.requireWallet()
		if err != nil {
			return nil, err
		}
		pubHex, sigHex, err := w.SignAuthChallenge(p.Challenge)
		if err != nil {
			return nil, err
		}
		return map[string]string{"challenge": p.Challenge, "pubkey": pubHex, "signature": sigHex}, nil

	case "parse_uri":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return uri.Parse(p.URI)

	case "token_fetch":
		var p struct {
			AssetID string `json:"asset_id"`
			Track   bool   `json:"track"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.fetchToken(p.AssetID, p.Track)

	case "token_list":
		return d.listTrackedTokens()

	case "token_remove":
		var p struct {
			AssetID string `json:"asset_id"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		d.removeTrackedToken(p.AssetID)
		return map[string]bool{"ok": true}, nil

	case "token_create":
		var p struct {
			Name          string `json:"name"`
			Symbol        string `json:"symbol"`
			Decimals      uint32 `json:"decimals"`
			InitialSupply uint64 `json:"initial_supply"`
			MaxSupply     uint64 `json:"max_supply"`
			Nonce         uint64 `json:"nonce"`
			Fee           uint64 `json:"fee"`
			Broadcast     bool   `json:"broadcast"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.createToken(p.Name, p.Symbol, p.Decimals, p.InitialSupply, p.MaxSupply, p.Nonce, p.Fee, p.Broadcast)

	case "token_send":
		var p struct {
			AssetID   string `json:"asset_id"`
			To        string `json:"to"`
			Amount    uint64 `json:"amount"`
			Fee       uint64 `json:"fee"`
			Broadcast bool   `json:"broadcast"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.sendToken(p.AssetID, p.To, p.Amount, p.Fee, p.Broadcast)

	case "send_transfer":
		var p struct {
			To        string `json:"to"`
			Amount    uint64 `json:"amount"`
			Fee       uint64 `json:"fee"`
			Broadcast bool   `json:"broadcast"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.sendTransfer(p.To, p.Amount, p.Fee, p.Broadcast)

	case "burn":
		var p struct {
			Amount    uint64 `json:"amount"`
			Fee       uint64 `json:"fee"`
			Memo      string `json:"memo"`
			Broadcast bool   `json:"broadcast"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.burn(p.Amount, p.Fee, p.Memo, p.Broadcast)

	case "mine_once":
		return d.mineOnce()

	case "set_auto_mine":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		if p.Enabled {
			_, _, netID, err := d.requireWallet()
			if err != nil {
				return nil, err
			}
			if netID != types.NetworkRegtest {
				return nil, errors.New("offline wallet mining is disabled on devnet/mainnet; mine on a connected rosariad node")
			}
		}
		d.mu.Lock()
		d.autoMine = p.Enabled
		d.mu.Unlock()
		return d.status(), nil

	case "node_info":
		d.mu.Lock()
		url, tok := d.cfg.RPCURL, d.cfg.RPCToken
		d.mu.Unlock()
		if url == "" {
			return nil, errors.New("rpc_url is empty")
		}
		return rosaria.NewClient(url, tok).GetNetworkInfo(context.Background())

	case "set_config":
		var p struct {
			RPCURL   *string `json:"rpc_url"`
			RPCToken *string `json:"rpc_token"`
			Relay    *string `json:"relay"`
			ProMode  *bool   `json:"pro_mode"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		d.mu.Lock()
		if p.RPCURL != nil {
			d.cfg.RPCURL = *p.RPCURL
		}
		if p.RPCToken != nil {
			d.cfg.RPCToken = *p.RPCToken
		}
		if p.Relay != nil {
			d.cfg.Relay = *p.Relay
		}
		if p.ProMode != nil {
			d.cfg.ProMode = *p.ProMode
		}
		d.saveConfig()
		d.mu.Unlock()
		return d.status(), nil

	case "chat_send":
		var p struct {
			To   string `json:"to"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		return d.sendChat(p.To, p.Text)

	case "chat_fetch":
		return d.fetchChat()

	case "chat_inbox":
		d.mu.Lock()
		out := append([]ChatItem(nil), d.inbox...)
		d.mu.Unlock()
		return out, nil

	case "messenger_bridge":
		w, _, netID, err := d.requireWallet()
		if err != nil {
			return nil, err
		}
		mPriv, mPub, err := w.DeriveMessengerKey()
		if err != nil {
			return nil, err
		}
		wPub := w.PrimaryAddress()
		d.mu.Lock()
		rpcURL, rpcTok, relay := d.cfg.RPCURL, d.cfg.RPCToken, d.cfg.Relay
		d.mu.Unlock()
		return map[string]any{
			"network_id":         netID,
			"wallet_address":     hex.EncodeToString(wPub[:]),
			"messenger_pub":      hex.EncodeToString(mPub[:]),
			"messenger_priv_hex": hex.EncodeToString(mPriv.Serialize()),
			"rpc_url":            rpcURL,
			"rpc_token":          rpcTok,
			"relay":              relay,
		}, nil

	case "notifications":
		d.mu.Lock()
		out := append([]Notification(nil), d.alerts...)
		d.mu.Unlock()
		return out, nil

	case "notifications_read":
		d.mu.Lock()
		for i := range d.alerts {
			d.alerts[i].Unread = false
		}
		d.mu.Unlock()
		return d.status(), nil

	case "export_backup":
		b, err := os.ReadFile(d.walletPath())
		if err != nil {
			return nil, err
		}
		return string(b), nil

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

func (d *Daemon) status() StatusView {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := os.Stat(d.walletPath())
	hasWallet := err == nil
	unread := 0
	for _, a := range d.alerts {
		if a.Unread {
			unread++
		}
	}
	v := StatusView{
		HasWallet:     hasWallet,
		Unlocked:      d.w != nil,
		NetworkID:     d.cfg.NetworkID,
		TipHeight:     d.tipHeight,
		AutoMine:      d.autoMine,
		ProMode:       d.cfg.ProMode,
		RPCURL:        d.cfg.RPCURL,
		RPCToken:      d.cfg.RPCToken,
		Relay:         d.cfg.Relay,
		DataDir:       d.dataDir,
		UnreadAlerts:  unread,
		DaemonPID:     os.Getpid(),
		UptimeSeconds: int64(time.Since(d.startedAt).Seconds()),
		LastError:     d.lastErr,
	}
	if d.w != nil {
		sum := d.w.Summary()
		pub := d.w.PrimaryAddress()
		v.NetworkID = sum.NetworkID
		v.Address = hex.EncodeToString(pub[:])
		v.Balance = sum.Balance
		v.UTXOCount = sum.UTXOCount
		if sum.TipHeight > v.TipHeight {
			v.TipHeight = sum.TipHeight
		}
		if _, mPub, err := d.w.DeriveMessengerKey(); err == nil {
			v.MessengerPub = hex.EncodeToString(mPub[:])
		}
	}
	return v
}

func (d *Daemon) requireWallet() (*wallet.Wallet, string, uint32, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.w == nil {
		return nil, "", 0, errors.New("wallet is locked")
	}
	return d.w, d.pass, d.w.Summary().NetworkID, nil
}

func (d *Daemon) syncWalletState(w *wallet.Wallet, netID uint32) (uint64, error) {
	d.mu.Lock()
	rpcURL, rpcTok := d.cfg.RPCURL, d.cfg.RPCToken
	d.mu.Unlock()

	if rpcURL != "" {
		ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
		err := w.SyncFromRPC(ctx, rpcURL, rpcTok)
		cancel()
		if err != nil {
			// Do not silently fall back to a stale local DB when a remote node is configured.
			return 0, fmt.Errorf("sync with node %s failed: %w", rpcURL, err)
		}
		return w.Summary().TipHeight, nil
	}
	st, err := storage.OpenNetwork(d.dbPath(netID), netID)
	if err != nil {
		return 0, err
	}
	defer st.Close()
	if err := w.Sync(st, nil); err != nil {
		return 0, err
	}
	tipH, _ := st.Tip()
	return tipH, nil
}

func (d *Daemon) syncLocal() (StatusView, error) {
	w, _, netID, err := d.requireWallet()
	if err != nil {
		return StatusView{}, err
	}
	prevBal := w.Summary().Balance
	tipH, err := d.syncWalletState(w, netID)
	if err != nil {
		return StatusView{}, err
	}
	d.mu.Lock()
	d.tipHeight = tipH
	d.lastErr = ""
	d.mu.Unlock()
	newBal := w.Summary().Balance
	if newBal > prevBal {
		d.pushAlert("Incoming RSRIA", fmt.Sprintf("+%d base units received", newBal-prevBal))
	}
	return d.status(), nil
}

func (d *Daemon) estimateFee(kind, toHex string, amount uint64, memo string) (wallet.FeeQuote, error) {
	w, _, netID, err := d.requireWallet()
	if err != nil {
		return wallet.FeeQuote{}, err
	}
	if _, err := d.syncWalletState(w, netID); err != nil {
		return wallet.FeeQuote{}, err
	}
	d.mu.Lock()
	rpcURL, rpcTok := d.cfg.RPCURL, d.cfg.RPCToken
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
	rate, minRate := wallet.FetchFeeRate(ctx, rpcURL, rpcTok)
	cancel()

	if kind == "burn" {
		return w.EstimateBurnFee(amount, memo, rate, minRate)
	}
	toPub, err := crypto.ParsePubKeyHex(toHex)
	if err != nil {
		return wallet.FeeQuote{}, err
	}
	return w.EstimateTransferFee(toPub, amount, rate, minRate)
}

func (d *Daemon) sendTransfer(toHex string, amount, fee uint64, broadcast bool) (map[string]string, error) {
	w, _, netID, err := d.requireWallet()
	if err != nil {
		return nil, err
	}
	toPub, err := crypto.ParsePubKeyHex(toHex)
	if err != nil {
		return nil, err
	}
	if _, err := d.syncWalletState(w, netID); err != nil {
		return nil, err
	}
	d.mu.Lock()
	url, tok := d.cfg.RPCURL, d.cfg.RPCToken
	d.mu.Unlock()

	var tx types.Tx
	usedFee := fee
	if fee == 0 {
		ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
		rate, minRate := wallet.FetchFeeRate(ctx, url, tok)
		cancel()
		var quote wallet.FeeQuote
		tx, quote, err = w.CreateTransferAuto(toPub, amount, rate, minRate)
		usedFee = quote.Fee
	} else {
		tx, err = w.CreateTransfer(toPub, amount, fee)
	}
	if err != nil {
		return nil, err
	}
	txHex := hex.EncodeToString(tx.MarshalCanonical())
	res := map[string]string{
		"tx_hex": txHex,
		"fee":    fmt.Sprintf("%d", usedFee),
		"weight": fmt.Sprintf("%d", weight.TxWeight(&tx)),
	}
	if broadcast && url != "" {
		txid, err := rosaria.NewClient(url, tok).SubmitTransaction(context.Background(), txHex)
		if err != nil {
			return nil, err
		}
		res["txid"] = txid
		d.pushAlert("Transfer Broadcast", "TXID: "+txid)
	}
	return res, nil
}

func (d *Daemon) burn(amount, fee uint64, memo string, broadcast bool) (map[string]string, error) {
	w, _, netID, err := d.requireWallet()
	if err != nil {
		return nil, err
	}
	if _, err := d.syncWalletState(w, netID); err != nil {
		return nil, err
	}
	d.mu.Lock()
	url, tok := d.cfg.RPCURL, d.cfg.RPCToken
	d.mu.Unlock()

	var tx types.Tx
	usedFee := fee
	if fee == 0 {
		ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
		rate, minRate := wallet.FetchFeeRate(ctx, url, tok)
		cancel()
		var quote wallet.FeeQuote
		tx, quote, err = w.CreateBurnAuto(amount, memo, rate, minRate)
		usedFee = quote.Fee
	} else {
		tx, err = w.CreateBurn(amount, fee, memo)
	}
	if err != nil {
		return nil, err
	}
	txHex := hex.EncodeToString(tx.MarshalCanonical())
	res := map[string]string{
		"tx_hex": txHex,
		"fee":    fmt.Sprintf("%d", usedFee),
		"weight": fmt.Sprintf("%d", weight.TxWeight(&tx)),
	}
	if broadcast && url != "" {
		txid, err := rosaria.NewClient(url, tok).SubmitTransaction(context.Background(), txHex)
		if err != nil {
			return nil, err
		}
		res["txid"] = txid
		d.pushAlert("Burn Broadcast", "TXID: "+txid)
	}
	return res, nil
}

func (d *Daemon) fetchToken(assetIDHex string, track bool) (TokenBalanceView, error) {
	aid, err := wallet.ParseAssetIDHex(assetIDHex)
	if err != nil {
		return TokenBalanceView{}, err
	}
	w, _, netID, err := d.requireWallet()
	if err != nil {
		return TokenBalanceView{}, err
	}
	if _, err := d.syncWalletState(w, netID); err != nil {
		return TokenBalanceView{}, err
	}
	d.mu.Lock()
	rpcURL, rpcTok := d.cfg.RPCURL, d.cfg.RPCToken
	d.mu.Unlock()

	aidHex := hex.EncodeToString(aid[:])
	view := TokenBalanceView{
		AssetID: aidHex,
		Balance: w.AssetBalance(aid),
	}
	if rpcURL != "" {
		ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
		info, err := rosaria.NewClient(rpcURL, rpcTok).GetAsset(ctx, aidHex)
		cancel()
		if err != nil {
			return TokenBalanceView{}, err
		}
		view.Name = info.Name
		view.Symbol = info.Symbol
		view.Decimals = info.Decimals
		view.Supply = info.Supply
		view.MaxSupply = info.MaxSupply
		view.AuthActive = info.AuthActive
	} else {
		st, err := storage.OpenNetwork(d.dbPath(netID), netID)
		if err != nil {
			return TokenBalanceView{}, err
		}
		defer st.Close()
		rec, ok := st.GetAsset(aid)
		if !ok {
			return TokenBalanceView{}, errors.New("asset not found")
		}
		view.Name = rec.Name
		view.Symbol = rec.Symbol
		view.Decimals = rec.Decimals
		view.Supply = rec.Supply
		view.MaxSupply = rec.MaxSupply
		view.AuthActive = rec.AuthActive
	}
	view.FormattedBalance = wallet.FormatAssetAmount(view.Balance, view.Decimals)

	if track {
		d.mu.Lock()
		found := false
		for _, id := range d.cfg.TrackedAssets {
			if id == aidHex {
				found = true
				break
			}
		}
		if !found {
			d.cfg.TrackedAssets = append(d.cfg.TrackedAssets, aidHex)
			d.saveConfig()
		}
		d.mu.Unlock()
	}
	return view, nil
}

func (d *Daemon) listTrackedTokens() ([]TokenBalanceView, error) {
	d.mu.Lock()
	ids := append([]string(nil), d.cfg.TrackedAssets...)
	d.mu.Unlock()
	out := make([]TokenBalanceView, 0, len(ids))
	for _, id := range ids {
		if v, err := d.fetchToken(id, false); err == nil {
			out = append(out, v)
		}
	}
	return out, nil
}

func (d *Daemon) removeTrackedToken(assetIDHex string) {
	aid, err := wallet.ParseAssetIDHex(assetIDHex)
	if err != nil {
		return
	}
	target := hex.EncodeToString(aid[:])
	d.mu.Lock()
	defer d.mu.Unlock()
	kept := d.cfg.TrackedAssets[:0]
	for _, id := range d.cfg.TrackedAssets {
		if id != target {
			kept = append(kept, id)
		}
	}
	d.cfg.TrackedAssets = kept
	d.saveConfig()
}

func (d *Daemon) createToken(name, symbol string, decimals uint32, initialSupply, maxSupply, nonce, fee uint64, broadcast bool) (map[string]any, error) {
	w, _, netID, err := d.requireWallet()
	if err != nil {
		return nil, err
	}
	if _, err := d.syncWalletState(w, netID); err != nil {
		return nil, err
	}
	d.mu.Lock()
	url, tok := d.cfg.RPCURL, d.cfg.RPCToken
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
	rate, minRate := wallet.FetchFeeRate(ctx, url, tok)
	cancel()

	tx, assetID, quote, err := w.CreateAsset(name, symbol, decimals, initialSupply, maxSupply, nonce, rate, minRate, fee)
	if err != nil {
		return nil, err
	}
	txHex := hex.EncodeToString(tx.MarshalCanonical())
	aidHex := hex.EncodeToString(assetID[:])
	txid := tx.TxID()
	res := map[string]any{
		"txid":     hex.EncodeToString(txid[:]),
		"asset_id": aidHex,
		"fee":      quote.Fee,
		"weight":   quote.Weight,
		"tx_hex":   txHex,
	}
	if broadcast && url != "" {
		subID, err := rosaria.NewClient(url, tok).SubmitTransaction(context.Background(), txHex)
		if err != nil {
			return nil, err
		}
		res["txid"] = subID
		d.pushAlert("RNA Token Created", symbol+" ("+aidHex[:12]+"...)")
	}
	return res, nil
}

func (d *Daemon) sendToken(assetIDHex, toHex string, amount, fee uint64, broadcast bool) (map[string]string, error) {
	aid, err := wallet.ParseAssetIDHex(assetIDHex)
	if err != nil {
		return nil, err
	}
	toPub, err := crypto.ParsePubKeyHex(toHex)
	if err != nil {
		return nil, err
	}
	w, _, netID, err := d.requireWallet()
	if err != nil {
		return nil, err
	}
	if _, err := d.syncWalletState(w, netID); err != nil {
		return nil, err
	}
	d.mu.Lock()
	url, tok := d.cfg.RPCURL, d.cfg.RPCToken
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
	rate, minRate := wallet.FetchFeeRate(ctx, url, tok)
	cancel()

	tx, quote, err := w.CreateAssetTransfer(aid, toPub, amount, rate, minRate, fee)
	if err != nil {
		return nil, err
	}
	txHex := hex.EncodeToString(tx.MarshalCanonical())
	res := map[string]string{
		"tx_hex": txHex,
		"fee":    fmt.Sprintf("%d", quote.Fee),
		"weight": fmt.Sprintf("%d", quote.Weight),
	}
	if broadcast && url != "" {
		txid, err := rosaria.NewClient(url, tok).SubmitTransaction(context.Background(), txHex)
		if err != nil {
			return nil, err
		}
		res["txid"] = txid
		d.pushAlert("RNA Transfer Broadcast", "TXID: "+txid)
	}
	return res, nil
}

func (d *Daemon) mineOnce() (map[string]any, error) {
	w, _, netID, err := d.requireWallet()
	if err != nil {
		return nil, err
	}
	if netID != types.NetworkRegtest {
		return nil, errors.New("offline wallet mining is disabled on devnet/mainnet; mine on a connected rosariad node")
	}
	st, err := storage.OpenNetwork(d.dbPath(netID), netID)
	if err != nil {
		return nil, err
	}
	defer st.Close()

	powFn := pow.HashSHA256d
	if netID == types.NetworkTestnet {
		powFn = pow.HashArgon2id
	}
	tipH, tipHash := st.Tip()
	nextH := tipH + 1
	nextBits, prevTS, err := st.ExpectedNextBits()
	if err != nil {
		return nil, err
	}
	ts := uint64(time.Now().Unix())
	if ts < prevTS {
		ts = prevTS
	}
	minerPub := w.PrimaryAddress()
	subsidy := economics.BlockSubsidy(netID, nextH)
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], nextH)
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   []types.TxOutput{{Value: subsidy, RecipientPubKey: minerPub[:]}},
	}
	blk := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    netID,
			Height:       nextH,
			PreviousHash: tipHash,
			MerkleRoot:   types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, []types.Hash{cb.TxID()}),
			Timestamp:    ts,
			Bits:         nextBits,
		},
		Transactions: []types.Tx{cb},
	}
	start := time.Now()
	if err := pow.SolveContext(d.ctx, &blk.Header, powFn, pow.WorkerConfig{
		Threads:       1,
		ThrottlePause: 2 * time.Millisecond,
	}); err != nil {
		return nil, err
	}
	elapsedMs := time.Since(start).Milliseconds()
	if err := st.ApplyBlock(&blk, subsidy); err != nil {
		return nil, err
	}
	if err := w.Sync(st, nil); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.tipHeight = nextH
	d.lastErr = ""
	d.mu.Unlock()
	bh := blk.Header.Hash()
	d.pushAlert(fmt.Sprintf("Block Mined #%d", nextH), fmt.Sprintf("Solved in %d ms", elapsedMs))
	return map[string]any{
		"height":     nextH,
		"hash":       hex.EncodeToString(bh[:]),
		"elapsed_ms": elapsedMs,
		"balance":    w.Summary().Balance,
	}, nil
}

func (d *Daemon) sendChat(toHex, text string) (string, error) {
	if text == "" {
		return "", errors.New("message text must not be empty")
	}
	w, _, _, err := d.requireWallet()
	if err != nil {
		return "", err
	}
	d.mu.Lock()
	relay := d.cfg.Relay
	d.mu.Unlock()
	if relay == "" {
		return "", errors.New("relay multiaddr is empty")
	}
	recPub, err := crypto.ParsePubKeyHex(toHex)
	if err != nil {
		return "", err
	}
	priv, _, err := w.DeriveMessengerKey()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(d.ctx, 15*time.Second)
	defer cancel()
	node, err := messenger.NewNode(ctx, messenger.Config{Identity: priv})
	if err != nil {
		return "", err
	}
	defer node.Close()
	msgID, err := node.SendDirect(ctx, relay, recPub, messenger.MsgKindText, [32]byte{}, []byte(text))
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(msgID[:]), nil
}

func (d *Daemon) fetchChat() ([]ChatItem, error) {
	w, _, _, err := d.requireWallet()
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	relay := d.cfg.Relay
	d.mu.Unlock()
	if relay == "" {
		return nil, errors.New("relay multiaddr is empty")
	}
	priv, _, err := w.DeriveMessengerKey()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(d.ctx, 15*time.Second)
	defer cancel()
	node, err := messenger.NewNode(ctx, messenger.Config{Identity: priv})
	if err != nil {
		return nil, err
	}
	defer node.Close()
	if _, err := node.FetchFromRelay(ctx, relay); err != nil {
		return nil, err
	}
	inbox := node.Inbox()
	if len(inbox) > 0 {
		d.mu.Lock()
		for _, m := range inbox {
			d.inbox = append([]ChatItem{{
				MsgID:      hex.EncodeToString(m.MsgID[:]),
				SenderPub:  hex.EncodeToString(m.SenderPub[:]),
				Text:       string(m.Body),
				ReceivedAt: m.ReceivedAt.Unix(),
			}}, d.inbox...)
		}
		if len(d.inbox) > 50 {
			d.inbox = d.inbox[:50]
		}
		d.mu.Unlock()
		d.pushAlert("New E2EE Messages", fmt.Sprintf("Received %d encrypted message(s)", len(inbox)))
	}
	d.mu.Lock()
	out := append([]ChatItem(nil), d.inbox...)
	d.mu.Unlock()
	return out, nil
}

// CallDaemon executes one JSON-over-Unix-socket RPC call against the running background daemon.
func CallDaemon(sockPath, method string, params any, out any) error {
	conn, err := net.DialTimeout("unix", sockPath, 2*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))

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
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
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
