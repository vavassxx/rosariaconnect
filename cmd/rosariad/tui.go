package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/vavassxx/rosariaconnect/internal/api"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/economics"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/p2p"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/termui"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
)

// nodeTUIConfig stores all configurable parameters for launching rosariad node.
type nodeTUIConfig struct {
	Devnet      bool   `json:"devnet"`
	LANMode     bool   `json:"lan_mode"`
	DBPath      string `json:"db_path"`
	ListenAddr  string `json:"listen_addr"`
	Bootstrap   string `json:"bootstrap"`
	RPCAddr     string `json:"rpc_addr"`
	RPCToken    string `json:"rpc_token"`
	RPCWrite    bool   `json:"rpc_write"`
	PruneKeep   uint64 `json:"prune_keep"`
	MinerPub    string `json:"miner_pub"`
	NodePub     string `json:"node_pub"`
	RelayPub    string `json:"relay_pub"`
	MineThreads int    `json:"mine_threads"`
}

func defaultNodeTUIConfig() nodeTUIConfig {
	return nodeTUIConfig{
		Devnet:      true,
		LANMode:     true,
		DBPath:      "./data/rosaria_devnet.db",
		ListenAddr:  "/ip4/0.0.0.0/tcp/19777",
		RPCAddr:     "0.0.0.0:19778",
		RPCWrite:    true,
		PruneKeep:   0,
		MineThreads: 1,
	}
}

func nodeTUIConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "rosaria-node-tui.json")
	}
	return filepath.Join(home, ".rosaria", "node-tui.json")
}

func loadNodeTUIConfig(path string) nodeTUIConfig {
	cfg := defaultNodeTUIConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	_ = json.Unmarshal(b, &cfg)
	if cfg.MineThreads <= 0 {
		cfg.MineThreads = 1
	}
	return cfg
}

func saveNodeTUIConfig(path string, cfg nodeTUIConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0600)
}

type nodeController struct {
	mu      sync.Mutex
	running bool
	cfg     nodeTUIConfig
	netID   uint32
	powFn   pow.HashFunc
	store   *storage.Store
	pool    *mempool.Pool
	node    *p2p.Node
	apiSrv  *api.Server
	ctx     context.Context
	cancel  context.CancelFunc
	rpcAddr string
	logs    []string
}

func (c *nodeController) log(msg string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg)
	c.logs = append([]string{line}, c.logs...)
	if len(c.logs) > 20 {
		c.logs = c.logs[:20]
	}
}

func (c *nodeController) Start(cfg nodeTUIConfig) error {
	c.Stop()

	if cfg.DBPath == "" {
		return errors.New("DB path is required")
	}
	if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0700); err != nil && filepath.Dir(cfg.DBPath) != "." {
		return err
	}
	if cfg.LANMode && cfg.RPCAddr == "127.0.0.1:19778" {
		cfg.RPCAddr = "0.0.0.0:19778"
	}
	if cfg.LANMode && cfg.RPCAddr != "" && cfg.RPCToken == "" {
		var tok [16]byte
		if _, err := rand.Read(tok[:]); err != nil {
			return err
		}
		cfg.RPCToken = hex.EncodeToString(tok[:])
	}

	st, netID, powFn, err := openStore(cfg.DBPath, cfg.Devnet, cfg.PruneKeep)
	if err != nil {
		return err
	}
	var peers []string
	for _, a := range strings.Split(cfg.Bootstrap, ",") {
		if s := strings.TrimSpace(a); s != "" {
			peers = append(peers, s)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	pool := mempool.New(mempool.DefaultConfig())
	n, err := p2p.NewNode(ctx, p2p.Config{
		NetworkID:        netID,
		ListenAddrs:      []string{cfg.ListenAddr},
		Bootstrap:        peers,
		BlockReward:      ledger.RegtestBlockReward,
		PoWFunc:          powFn,
		EnableMDNS:       cfg.LANMode,
		AdvertiseRPCPort: parseRPCPort(cfg.RPCAddr),
	}, st, pool)
	if err != nil {
		cancel()
		_ = st.Close()
		return err
	}

	var apiSrv *api.Server
	var boundRPC string
	if strings.TrimSpace(cfg.RPCAddr) != "" {
		apiSrv, err = api.NewServer(api.Config{
			ListenAddr: cfg.RPCAddr,
			AuthToken:  cfg.RPCToken,
			NetworkID:  netID,
			AllowWrite: cfg.RPCWrite,
		}, st, pool, n)
		if err != nil {
			_ = n.Close()
			cancel()
			_ = st.Close()
			return err
		}
		if err := apiSrv.Start(); err != nil {
			_ = n.Close()
			cancel()
			_ = st.Close()
			return err
		}
		n.SetOnBlock(apiSrv.PublishBlock)
		boundRPC = apiSrv.Addr()
	}

	c.mu.Lock()
	c.running = true
	c.cfg = cfg
	c.netID = netID
	c.powFn = powFn
	c.store = st
	c.pool = pool
	c.node = n
	c.apiSrv = apiSrv
	c.ctx = ctx
	c.cancel = cancel
	c.rpcAddr = boundRPC
	c.mu.Unlock()
	c.log(fmt.Sprintf("Node started (net=%d, rpc=%s)", netID, boundRPC))
	return nil
}

func (c *nodeController) Stop() {
	c.mu.Lock()
	if !c.running {
		c.mu.Unlock()
		return
	}
	c.running = false
	apiSrv := c.apiSrv
	n := c.node
	st := c.store
	cancel := c.cancel
	c.apiSrv = nil
	c.node = nil
	c.store = nil
	c.cancel = nil
	c.mu.Unlock()

	if apiSrv != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = apiSrv.Close(closeCtx)
		closeCancel()
	}
	if n != nil {
		_ = n.Close()
	}
	if cancel != nil {
		cancel()
	}
	if st != nil {
		_ = st.Close()
	}
	c.log("Node stopped")
}

func (c *nodeController) MineOne() (uint64, int64, error) {
	c.mu.Lock()
	if !c.running || c.store == nil || c.node == nil {
		c.mu.Unlock()
		return 0, 0, errors.New("start the node before mining")
	}
	cfg := c.cfg
	st := c.store
	pool := c.pool
	n := c.node
	apiSrv := c.apiSrv
	ctx := c.ctx
	netID := c.netID
	powFn := c.powFn
	c.mu.Unlock()

	if strings.TrimSpace(cfg.MinerPub) == "" {
		return 0, 0, errors.New("set Miner PubKey in Config (or press Gen Key)")
	}
	minerPub, err := crypto.ParsePubKeyHex(cfg.MinerPub)
	if err != nil {
		return 0, 0, fmt.Errorf("miner pubkey: %w", err)
	}
	var nodePub, relayPub [crypto.PubKeySize]byte
	hasNode := strings.TrimSpace(cfg.NodePub) != ""
	if hasNode {
		nodePub, err = crypto.ParsePubKeyHex(cfg.NodePub)
		if err != nil {
			return 0, 0, fmt.Errorf("node pubkey: %w", err)
		}
	}
	hasRelay := strings.TrimSpace(cfg.RelayPub) != ""
	if hasRelay {
		relayPub, err = crypto.ParsePubKeyHex(cfg.RelayPub)
		if err != nil {
			return 0, 0, fmt.Errorf("relay pubkey: %w", err)
		}
	}

	tipH, tipHash := st.Tip()
	nextH := tipH + 1
	nextBits, prevTS, err := st.ExpectedNextBits()
	if err != nil {
		return 0, 0, err
	}
	ts := uint64(time.Now().Unix())
	if ts < prevTS {
		ts = prevTS
	}

	var selected []types.Tx
	var totalFees uint64
	if pool != nil {
		selected, totalFees = st.FilterBlockTxs(pool.SelectForBlock(weight.MinBlockWeight))
	}

	subsidy := economics.BlockSubsidy(netID, nextH)
	minerSub, nodeReward, relayReward := economics.SplitBlockSubsidy(subsidy, hasNode, hasRelay)
	minerTotal, ov := bits.Add64(minerSub, totalFees, 0)
	if ov != 0 {
		minerTotal = minerSub
		selected = nil
	}
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], nextH)
	outputs := []types.TxOutput{{Value: minerTotal, RecipientPubKey: minerPub[:]}}
	if hasNode && nodeReward > 0 {
		outputs = append(outputs, types.TxOutput{Value: nodeReward, RecipientPubKey: nodePub[:]})
	}
	if hasRelay && relayReward > 0 {
		outputs = append(outputs, types.TxOutput{Value: relayReward, RecipientPubKey: relayPub[:]})
	}
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   outputs,
	}
	allTxs := append([]types.Tx{cb}, selected...)
	txids := make([]types.Hash, len(allTxs))
	for i := range allTxs {
		txids[i] = allTxs[i].TxID()
	}
	blk := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    netID,
			Height:       nextH,
			PreviousHash: tipHash,
			MerkleRoot:   types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, txids),
			Timestamp:    ts,
			Bits:         nextBits,
		},
		Transactions: allTxs,
	}
	start := time.Now()
	if err := pow.SolveContext(ctx, &blk.Header, powFn, pow.WorkerConfig{
		Threads:       cfg.MineThreads,
		ThrottlePause: 2 * time.Millisecond,
	}); err != nil {
		return 0, 0, err
	}
	elapsed := time.Since(start).Milliseconds()
	if err := st.ApplyBlock(&blk, subsidy); err != nil {
		return 0, 0, err
	}
	if pool != nil {
		pool.RemoveConfirmed(selected)
	}
	if apiSrv != nil {
		apiSrv.PublishBlock(&blk)
	}
	n.BroadcastBlock(&blk)
	c.log(fmt.Sprintf("Mined block #%d (%d tx) in %d ms", nextH, len(allTxs), elapsed))
	return nextH, elapsed, nil
}

type nodeSnapshot struct {
	Running  bool
	Metrics  p2p.Metrics
	LANAddrs []string
	RPCAddr  string
	RPCToken string
	Logs     []string
}

func (c *nodeController) Snapshot() nodeSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := nodeSnapshot{
		Running:  c.running,
		RPCAddr:  c.rpcAddr,
		RPCToken: c.cfg.RPCToken,
		Logs:     append([]string(nil), c.logs...),
	}
	if c.running && c.node != nil {
		s.Metrics = c.node.Metrics()
		for _, a := range c.node.Addrs() {
			if strings.Contains(a, "/ip4/192.168.") || strings.Contains(a, "/ip4/10.") || strings.Contains(a, "/ip4/172.") {
				s.LANAddrs = append(s.LANAddrs, a)
			}
		}
	}
	return s
}

func cmdNodeTUI() error {
	fd := int(os.Stdin.Fd())
	old, err := termui.EnableRawMode(fd)
	if err != nil {
		return err
	}
	defer termui.Restore(fd, old)

	fmt.Print("\x1b[?1049h\x1b[?25l")
	defer fmt.Print("\x1b[?25h\x1b[?1049l\x1b[0m")

	cfgPath := nodeTUIConfigPath()
	cfg := loadNodeTUIConfig(cfgPath)
	pruneStr := strconv.FormatUint(cfg.PruneKeep, 10)
	threadsStr := strconv.Itoa(cfg.MineThreads)
	ctrl := &nodeController{}
	defer ctrl.Stop()

	tab := 0 // 0=Config, 1=Dashboard
	focus := 0
	editing := false
	flash := "Configure your node and press Enter on [Start Node]"
	flashErr := false
	quit := false

	type keyEv struct {
		kind int
		r    rune
	}
	const (
		kUp = iota + 1
		kDown
		kTab
		kEnter
		kBS
		kEsc
		kCtrlC
		kRune
	)
	keys := make(chan keyEv, 32)
	go func() {
		buf := make([]byte, 32)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || n == 0 {
				return
			}
			b := buf[:n]
			if n == 1 {
				switch b[0] {
				case 3:
					keys <- keyEv{kCtrlC, 0}
				case 9:
					keys <- keyEv{kTab, 0}
				case 13, 10:
					keys <- keyEv{kEnter, 0}
				case 27:
					keys <- keyEv{kEsc, 0}
				case 127, 8:
					keys <- keyEv{kBS, 0}
				default:
					r, _ := utf8.DecodeRune(b)
					if r >= 32 {
						keys <- keyEv{kRune, r}
					}
				}
				continue
			}
			if b[0] == 27 && n >= 3 && b[1] == '[' {
				if b[2] == 'A' {
					keys <- keyEv{kUp, 0}
					continue
				}
				if b[2] == 'B' {
					keys <- keyEv{kDown, 0}
					continue
				}
			}
			for len(b) > 0 {
				r, sz := utf8.DecodeRune(b)
				if r >= 32 {
					keys <- keyEv{kRune, r}
				}
				b = b[sz:]
			}
		}
	}()

	sigWinch := make(chan os.Signal, 2)
	signal.Notify(sigWinch, syscall.SIGWINCH)
	defer signal.Stop(sigWinch)

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	fieldPtr := func() *string {
		if tab != 0 {
			return nil
		}
		switch focus {
		case 2:
			return &cfg.DBPath
		case 3:
			return &cfg.ListenAddr
		case 4:
			return &cfg.Bootstrap
		case 5:
			return &cfg.RPCAddr
		case 6:
			return &cfg.RPCToken
		case 8:
			return &pruneStr
		case 9:
			return &cfg.MinerPub
		case 10:
			return &cfg.NodePub
		case 11:
			return &cfg.RelayPub
		case 12:
			return &threadsStr
		}
		return nil
	}

	maxFocus := func() int {
		if tab == 0 {
			return 16 // 13:GenKey, 14:Save, 15:Start, 16:Stop
		}
		return 2 // 0:Start/Restart, 1:Stop, 2:Mine 1 Block
	}

	render := func() {
		w, _ := termui.Size()
		if w > 96 {
			w = 96
		}
		snap := ctrl.Snapshot()
		var b strings.Builder
		b.WriteString("\x1b[2J\x1b[H")
		stateTag := "\x1b[38;2;248;113;113m○ STOPPED\x1b[0m"
		if snap.Running {
			stateTag = "\x1b[38;2;52;211;153m● RUNNING\x1b[0m"
		}
		netTag := "REGTEST"
		if cfg.Devnet {
			netTag = "DEVNET"
		}
		b.WriteString(fmt.Sprintf("\x1b[1mRosariaConnect Node TUI\x1b[0m  \x1b[38;2;56;189;248m%s\x1b[0m  %s\r\n", netTag, stateTag))
		if tab == 0 {
			b.WriteString("\x1b[38;2;56;189;248m\x1b[1m[1:Config]\x1b[0m  \x1b[38;2;100;116;139m2:Dashboard\x1b[0m\r\n\r\n")
		} else {
			b.WriteString("\x1b[38;2;100;116;139m1:Config\x1b[0m  \x1b[38;2;56;189;248m\x1b[1m[2:Dashboard]\x1b[0m\r\n\r\n")
		}

		row := func(idx int, label, val string) {
			p := "  "
			col := "\x1b[38;2;148;163;184m"
			if focus == idx {
				p = "> "
				col = "\x1b[38;2;56;189;248m\x1b[1m"
				if editing {
					val += "█"
				}
			}
			b.WriteString(fmt.Sprintf("%s%s%-16s %s\x1b[0m\r\n", col, p, label+":", val))
		}
		btn := func(idx int, label string) string {
			if focus == idx {
				return "\x1b[38;2;56;189;248m\x1b[1m[ " + label + " ]\x1b[0m"
			}
			return "\x1b[38;2;100;116;139m[ " + label + " ]\x1b[0m"
		}

		if tab == 0 {
			row(0, "Network", map[bool]string{true: "Devnet (Argon2id + DAA)", false: "Regtest (SHA256d)"}[cfg.Devnet])
			row(1, "LAN 192.168.x.x", map[bool]string{true: "ON (mDNS/UDP + 0.0.0.0 RPC)", false: "OFF"}[cfg.LANMode])
			row(2, "DB Path", cfg.DBPath)
			row(3, "P2P Listen", cfg.ListenAddr)
			row(4, "Bootstrap", cfg.Bootstrap)
			row(5, "RPC Address", cfg.RPCAddr)
			row(6, "RPC Token", cfg.RPCToken)
			row(7, "Allow RPC Write", map[bool]string{true: "ON", false: "OFF"}[cfg.RPCWrite])
			row(8, "Prune Keep", pruneStr)
			row(9, "Miner PubKey", cfg.MinerPub)
			row(10, "Node Pub (2%)", cfg.NodePub)
			row(11, "Relay Pub (1%)", cfg.RelayPub)
			row(12, "Mine Threads", threadsStr)
			b.WriteString("\r\n  " + btn(13, "Gen Miner Key") + "  " + btn(14, "Save Config") + "  " + btn(15, "Start/Restart Node") + "  " + btn(16, "Stop") + "\r\n")
		} else {
			b.WriteString(fmt.Sprintf("  Tip Height: #%d  |  UTXOs: %d  |  Mempool: %d\r\n", snap.Metrics.TipHeight, snap.Metrics.UTXOCount, snap.Metrics.MempoolSize))
			b.WriteString(fmt.Sprintf("  Peers: %d  |  Banned: %d  |  Blocks Rx: %d  |  Txs Rx: %d\r\n", snap.Metrics.PeersCount, snap.Metrics.BannedPeers, snap.Metrics.BlocksReceived, snap.Metrics.TxsReceived))
			b.WriteString(fmt.Sprintf("  RPC: %s  |  Token: %s\r\n", snap.RPCAddr, snap.RPCToken))
			if len(snap.LANAddrs) > 0 {
				b.WriteString(fmt.Sprintf("  LAN Multiaddr: %s\r\n", snap.LANAddrs[0]))
			}
			b.WriteString("\r\n  " + btn(0, "Start/Restart Node") + "  " + btn(1, "Stop Node") + "  " + btn(2, "Mine 1 Block") + "\r\n\r\n")
			b.WriteString("  Recent Events:\r\n")
			for i, l := range snap.Logs {
				if i >= 6 {
					break
				}
				b.WriteString("    " + l + "\r\n")
			}
		}

		if flash != "" {
			c := "\x1b[38;2;52;211;153m"
			if flashErr {
				c = "\x1b[38;2;248;113;113m"
			}
			b.WriteString("\r\n  " + c + flash + "\x1b[0m\r\n")
		}
		help := "Tab/↑↓:Move  Enter:Edit/Action  1-2:Tabs  q:Quit"
		if editing {
			help = "EDITING — Type text  Enter/Esc:Done  Backspace:Delete"
		}
		b.WriteString("\r\n  \x1b[38;2;100;116;139m" + help + "\x1b[0m")
		fmt.Print(b.String())
	}

	syncNumericFields := func() {
		if v, err := strconv.ParseUint(strings.TrimSpace(pruneStr), 10, 64); err == nil {
			cfg.PruneKeep = v
		}
		if v, err := strconv.Atoi(strings.TrimSpace(threadsStr)); err == nil && v > 0 {
			cfg.MineThreads = v
		}
	}

	render()
	for !quit {
		select {
		case ev := <-keys:
			if ev.kind == kCtrlC {
				quit = true
				continue
			}
			if editing {
				ptr := fieldPtr()
				if ptr == nil {
					editing = false
					continue
				}
				switch ev.kind {
				case kEsc, kEnter:
					editing = false
					syncNumericFields()
				case kBS:
					r := []rune(*ptr)
					if len(r) > 0 {
						*ptr = string(r[:len(r)-1])
					}
				case kRune:
					*ptr += string(ev.r)
				}
				render()
				continue
			}
			switch ev.kind {
			case kUp:
				if focus > 0 {
					focus--
				}
			case kDown, kTab:
				if focus < maxFocus() {
					focus++
				} else {
					focus = 0
				}
			case kRune:
				switch ev.r {
				case 'q', 'Q':
					quit = true
				case '1':
					tab, focus = 0, 0
				case '2':
					tab, focus = 1, 0
				}
			case kEnter:
				if ptr := fieldPtr(); ptr != nil {
					editing = true
				} else if tab == 0 {
					syncNumericFields()
					switch focus {
					case 0:
						cfg.Devnet = !cfg.Devnet
					case 1:
						cfg.LANMode = !cfg.LANMode
						if cfg.LANMode && cfg.RPCAddr == "127.0.0.1:19778" {
							cfg.RPCAddr = "0.0.0.0:19778"
						}
					case 7:
						cfg.RPCWrite = !cfg.RPCWrite
					case 13:
						if _, pub, err := crypto.GenerateKey(); err == nil {
							cfg.MinerPub = hex.EncodeToString(pub[:])
							flash, flashErr = "Generated new Miner PubKey", false
						}
					case 14:
						if err := saveNodeTUIConfig(cfgPath, cfg); err != nil {
							flash, flashErr = err.Error(), true
						} else {
							flash, flashErr = "Saved config to "+cfgPath, false
						}
					case 15:
						if err := ctrl.Start(cfg); err != nil {
							flash, flashErr = err.Error(), true
						} else {
							cfg = ctrl.cfg
							tab, focus = 1, 0
							flash, flashErr = "Node running!", false
						}
					case 16:
						ctrl.Stop()
						flash, flashErr = "Node stopped", false
					}
				} else {
					switch focus {
					case 0:
						syncNumericFields()
						if err := ctrl.Start(cfg); err != nil {
							flash, flashErr = err.Error(), true
						} else {
							cfg = ctrl.cfg
							flash, flashErr = "Node running!", false
						}
					case 1:
						ctrl.Stop()
						flash, flashErr = "Node stopped", false
					case 2:
						flash, flashErr = "Mining block...", false
						render()
						h, ms, err := ctrl.MineOne()
						if err != nil {
							flash, flashErr = err.Error(), true
						} else {
							flash, flashErr = fmt.Sprintf("Mined block #%d in %d ms", h, ms), false
						}
					}
				}
			}
			if !quit {
				render()
			}
		case <-sigWinch:
			render()
		case <-ticker.C:
			render()
		}
	}
	return nil
}
