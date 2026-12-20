// Package p2p implements the RosariaConnect libp2p chain network,
// block/transaction propagation, chain synchronization, and peer spam protection.
package p2p

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"sync"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/multiformats/go-multiaddr"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

const (
	maxP2PMsgSize  = 8 * 1024 * 1024 // 8 MiB hard wire cap
	maxSeenCache   = 10_000
	streamTimeout  = 10 * time.Second
	banThreshold   = 100
	banDuration    = 15 * time.Minute
	syncBatchLimit = 64
)

const (
	msgStatus    byte = 1
	msgGetBlocks byte = 2
	msgBlocks    byte = 3
	msgNewBlock  byte = 4
	msgNewTx     byte = 5
)

// Config configures a RosariaConnect P2P node.
type Config struct {
	NetworkID        uint32
	ListenAddrs      []string
	Bootstrap        []string
	MaxPeers         int
	BlockReward      uint64
	PoWFunc          pow.HashFunc
	EnableNAT        bool
	EnableMDNS       bool
	AdvertiseRPCPort int // optional Core API TCP port included in LAN discovery beacons
}

// Metrics reports node network, chain, and storage counters.
type Metrics struct {
	PeerID         string `json:"peer_id"`
	PeersCount     int    `json:"peers_count"`
	TipHeight      uint64 `json:"tip_height"`
	TipHash        string `json:"tip_hash"`
	UTXOCount      int    `json:"utxo_count"`
	MempoolSize    int    `json:"mempool_size"`
	BlocksReceived uint64 `json:"blocks_received"`
	TxsReceived    uint64 `json:"txs_received"`
	BannedPeers    int    `json:"banned_peers"`
}

// Node wraps a libp2p host, chain store, mempool, and sync/gossip handlers.
type Node struct {
	ctx    context.Context
	cancel context.CancelFunc
	host   host.Host
	proto  protocol.ID
	cfg    Config
	store  *storage.Store
	pool   *mempool.Pool

	mu         sync.Mutex
	seenBlocks map[types.Hash]struct{}
	seenTxs    map[types.Hash]struct{}
	syncing    map[peer.ID]bool
	banScores  map[peer.ID]int
	banned     map[peer.ID]time.Time
	onBlock    func(*types.Block)

	streamSem chan struct{}
	powSem    chan struct{}

	blocksReceived atomic.Uint64
	txsReceived    atomic.Uint64
}

// SetOnBlock registers an optional callback invoked whenever a new block is accepted via P2P.
func (n *Node) SetOnBlock(fn func(*types.Block)) {
	n.mu.Lock()
	n.onBlock = fn
	n.mu.Unlock()
}

func (n *Node) notifyBlock(blk *types.Block) {
	n.mu.Lock()
	cb := n.onBlock
	n.mu.Unlock()
	if cb != nil {
		cb(blk)
	}
}

func (n *Node) checkPoW(h *types.BlockHeader) error {
	select {
	case n.powSem <- struct{}{}:
		defer func() { <-n.powSem }()
	case <-n.ctx.Done():
		return n.ctx.Err()
	}
	return pow.CheckWith(h, n.cfg.PoWFunc)
}

// NewNode creates and starts a libp2p Node bound to store and pool.
func NewNode(parentCtx context.Context, cfg Config, store *storage.Store, pool *mempool.Pool) (*Node, error) {
	if cfg.MaxPeers <= 0 {
		cfg.MaxPeers = 32
	}
	if cfg.PoWFunc == nil {
		cfg.PoWFunc = pow.HashSHA256d
	}
	if len(cfg.ListenAddrs) == 0 {
		cfg.ListenAddrs = []string{"/ip4/127.0.0.1/tcp/0"}
	}

	opts := []libp2p.Option{libp2p.ListenAddrStrings(cfg.ListenAddrs...)}
	if cfg.EnableNAT {
		opts = append(opts, libp2p.NATPortMap(), libp2p.EnableHolePunching(), libp2p.EnableNATService())
	}
	h, err := libp2p.New(opts...)
	if err != nil {
		return nil, fmt.Errorf("p2p: libp2p.New: %w", err)
	}

	ctx, cancel := context.WithCancel(parentCtx)
	n := &Node{
		ctx:        ctx,
		cancel:     cancel,
		host:       h,
		proto:      protocol.ID(fmt.Sprintf("/rosaria/chain/%d/1.0.0", cfg.NetworkID)),
		cfg:        cfg,
		store:      store,
		pool:       pool,
		seenBlocks: make(map[types.Hash]struct{}),
		seenTxs:    make(map[types.Hash]struct{}),
		syncing:    make(map[peer.ID]bool),
		banScores:  make(map[peer.ID]int),
		banned:     make(map[peer.ID]time.Time),
		streamSem:  make(chan struct{}, 32),
		powSem:     make(chan struct{}, 4),
	}

	h.SetStreamHandler(n.proto, n.handleStream)
	h.Network().Notify(&network.NotifyBundle{
		ConnectedF: func(net network.Network, conn network.Conn) {
			pid := conn.RemotePeer()
			if n.isBanned(pid) || len(net.Peers()) > n.cfg.MaxPeers {
				_ = conn.Close()
				return
			}
			go n.syncWithPeer(pid)
		},
	})

	if cfg.EnableMDNS {
		n.startLANDiscovery()
	}

	for _, addrStr := range cfg.Bootstrap {
		if err := n.ConnectAddr(ctx, addrStr); err != nil {
			// Bootstrap peers may not be online yet; caller can retry or rely on inbound peers.
			continue
		}
	}

	return n, nil
}

// Close shuts down the libp2p host.
func (n *Node) Close() error {
	n.cancel()
	return n.host.Close()
}

// Addrs returns the node's full multiaddrs including /p2p/<peerID>.
func (n *Node) Addrs() []string {
	addrs := n.host.Addrs()
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, fmt.Sprintf("%s/p2p/%s", a.String(), n.host.ID().String()))
	}
	return out
}

// ConnectAddr dials a peer multiaddr (with /p2p/<id>).
func (n *Node) ConnectAddr(ctx context.Context, maddr string) error {
	if len(n.host.Network().Peers()) >= n.cfg.MaxPeers {
		return errors.New("p2p: max peers reached")
	}
	ma, err := multiaddr.NewMultiaddr(maddr)
	if err != nil {
		return err
	}
	info, err := peer.AddrInfoFromP2pAddr(ma)
	if err != nil {
		return err
	}
	if info.ID == n.host.ID() || n.isBanned(info.ID) {
		return nil
	}
	return n.host.Connect(ctx, *info)
}

// Metrics returns a snapshot of node metrics.
func (n *Node) Metrics() Metrics {
	h, hash := n.store.Tip()
	n.mu.Lock()
	bannedCount := len(n.banned)
	n.mu.Unlock()
	return Metrics{
		PeerID:         n.host.ID().String(),
		PeersCount:     len(n.host.Network().Peers()),
		TipHeight:      h,
		TipHash:        fmt.Sprintf("%x", hash),
		UTXOCount:      n.store.UTXOCount(),
		MempoolSize:    n.pool.Len(),
		BlocksReceived: n.blocksReceived.Load(),
		TxsReceived:    n.txsReceived.Load(),
		BannedPeers:    bannedCount,
	}
}

func (n *Node) markSeenBlockLocked(h types.Hash) bool {
	if _, seen := n.seenBlocks[h]; seen {
		return true
	}
	if len(n.seenBlocks) >= maxSeenCache {
		clear(n.seenBlocks)
	}
	n.seenBlocks[h] = struct{}{}
	return false
}

func (n *Node) markSeenTxLocked(h types.Hash) bool {
	if _, seen := n.seenTxs[h]; seen {
		return true
	}
	if len(n.seenTxs) >= maxSeenCache {
		clear(n.seenTxs)
	}
	n.seenTxs[h] = struct{}{}
	return false
}

// BroadcastBlock marks blk as seen and pushes it to all connected peers.
func (n *Node) BroadcastBlock(blk *types.Block) {
	bh := blk.Header.Hash()
	n.mu.Lock()
	n.markSeenBlockLocked(bh)
	n.mu.Unlock()
	n.gossip(msgNewBlock, blk.MarshalCanonical(), "")
}

// BroadcastTx marks tx as seen and pushes it to all connected peers.
func (n *Node) BroadcastTx(tx *types.Tx) {
	txid := tx.TxID()
	n.mu.Lock()
	n.markSeenTxLocked(txid)
	n.mu.Unlock()
	n.gossip(msgNewTx, tx.MarshalCanonical(), "")
}

func (n *Node) gossip(msgType byte, payload []byte, exclude peer.ID) {
	for _, pid := range n.host.Network().Peers() {
		if pid == exclude || n.isBanned(pid) {
			continue
		}
		go func(p peer.ID) {
			ctx, cancel := context.WithTimeout(n.ctx, 5*time.Second)
			defer cancel()
			s, err := n.host.NewStream(ctx, p, n.proto)
			if err != nil {
				return
			}
			defer s.Close()
			_ = s.SetWriteDeadline(time.Now().Add(streamTimeout))
			if err := writeFrame(s, msgType, payload); err != nil {
				_ = s.Reset()
			}
		}(pid)
	}
}

func (n *Node) handleStream(s network.Stream) {
	defer s.Close()
	pid := s.Conn().RemotePeer()
	if n.isBanned(pid) {
		_ = s.Reset()
		return
	}
	select {
	case n.streamSem <- struct{}{}:
		defer func() { <-n.streamSem }()
	default:
		_ = s.Reset()
		return
	}

	_ = s.SetReadDeadline(time.Now().Add(streamTimeout))
	msgType, payload, err := readFrame(s)
	if err != nil {
		if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, network.ErrReset) {
			n.penalize(pid, 10)
		}
		return
	}

	switch msgType {
	case msgStatus:
		_ = s.SetWriteDeadline(time.Now().Add(streamTimeout))
		_ = writeFrame(s, msgStatus, n.encodeStatus())
		_, peerHash, peerWork, err := decodeStatus(payload)
		if err != nil {
			n.penalize(pid, 50)
			return
		}
		_, localHash := n.store.Tip()
		if peerWork.Cmp(n.store.TipWork()) > 0 || (peerWork.Cmp(n.store.TipWork()) == 0 && peerHash != localHash) {
			go n.syncWithPeer(pid)
		}

	case msgGetBlocks:
		if len(payload) != 12 {
			n.penalize(pid, 50)
			return
		}
		fromH := binary.LittleEndian.Uint64(payload[:8])
		limit := binary.LittleEndian.Uint32(payload[8:12])
		if limit > syncBatchLimit {
			limit = syncBatchLimit
		}
		_ = s.SetWriteDeadline(time.Now().Add(streamTimeout))
		_ = writeFrame(s, msgBlocks, n.encodeBlocksBatch(fromH, limit))

	case msgNewBlock:
		n.handleIncomingBlock(pid, payload)

	case msgNewTx:
		n.handleIncomingTx(pid, payload)

	default:
		n.penalize(pid, 25)
	}
}

func (n *Node) handleIncomingBlock(pid peer.ID, payload []byte) {
	var blk types.Block
	if err := blk.UnmarshalCanonical(payload); err != nil {
		n.penalize(pid, 50)
		return
	}
	bh := blk.Header.Hash()

	n.mu.Lock()
	_, alreadySeen := n.seenBlocks[bh]
	n.mu.Unlock()
	if alreadySeen {
		return
	}

	if err := n.checkPoW(&blk.Header); err != nil {
		if n.ctx.Err() == nil {
			n.penalize(pid, 100)
		}
		return
	}

	err := n.store.ApplyBlock(&blk, n.cfg.BlockReward)
	if errors.Is(err, storage.ErrDuplicateBlock) {
		n.mu.Lock()
		n.markSeenBlockLocked(bh)
		n.mu.Unlock()
		return
	}
	if errors.Is(err, storage.ErrInvalidChainLink) {
		// Parent missing (or fork); trigger sync from peer.
		go n.syncWithPeer(pid)
		return
	}
	if err != nil {
		n.penalize(pid, 50)
		return
	}

	n.mu.Lock()
	n.markSeenBlockLocked(bh)
	n.mu.Unlock()

	n.blocksReceived.Add(1)
	n.pool.RemoveConfirmed(blk.Transactions)
	n.pool.Revalidate(n.store)
	n.notifyBlock(&blk)
	n.gossip(msgNewBlock, payload, pid)
}

func (n *Node) handleIncomingTx(pid peer.ID, payload []byte) {
	var tx types.Tx
	if err := tx.UnmarshalCanonical(payload); err != nil {
		n.penalize(pid, 50)
		return
	}
	txid := tx.TxID()

	n.mu.Lock()
	if n.markSeenTxLocked(txid) {
		n.mu.Unlock()
		return
	}
	n.mu.Unlock()

	if err := n.pool.Add(&tx, n.store); err != nil {
		return
	}
	n.txsReceived.Add(1)
	n.gossip(msgNewTx, payload, pid)
}

func (n *Node) syncWithPeer(pid peer.ID) {
	n.mu.Lock()
	if n.syncing[pid] {
		n.mu.Unlock()
		return
	}
	n.syncing[pid] = true
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		delete(n.syncing, pid)
		n.mu.Unlock()
	}()

	statusCtx, statusCancel := context.WithTimeout(n.ctx, streamTimeout)
	s, err := n.host.NewStream(statusCtx, pid, n.proto)
	statusCancel()
	if err != nil {
		return
	}
	_ = s.SetDeadline(time.Now().Add(streamTimeout))
	if err := writeFrame(s, msgStatus, n.encodeStatus()); err != nil {
		_ = s.Close()
		return
	}
	mType, payload, err := readFrame(s)
	_ = s.Close()
	if err != nil || mType != msgStatus {
		return
	}

	peerHeight, _, peerWork, err := decodeStatus(payload)
	if err != nil {
		n.penalize(pid, 50)
		return
	}
	if peerWork.Cmp(n.store.TipWork()) <= 0 {
		return
	}

	localH, _ := n.store.Tip()
	fromH := localH + 1
	if localH > 0 {
		anchor := localH
		if peerHeight < anchor {
			anchor = peerHeight
		}
		if anchor > 16 {
			fromH = anchor - 16
		} else {
			fromH = 1
		}
	}

	hasRewound := false
	for fromH <= peerHeight {
		batchCtx, batchCancel := context.WithTimeout(n.ctx, 30*time.Second)
		s2, err := n.host.NewStream(batchCtx, pid, n.proto)
		batchCancel()
		if err != nil {
			return
		}
		_ = s2.SetDeadline(time.Now().Add(30 * time.Second))
		var req [12]byte
		binary.LittleEndian.PutUint64(req[:8], fromH)
		binary.LittleEndian.PutUint32(req[8:12], syncBatchLimit)
		err = writeFrame(s2, msgGetBlocks, req[:])
		if err != nil {
			_ = s2.Close()
			return
		}
		rt, bPayload, err := readFrame(s2)
		_ = s2.Close()
		if err != nil || rt != msgBlocks {
			return
		}
		blocks, err := decodeBlocksBatch(bPayload)
		if err != nil || len(blocks) > syncBatchLimit {
			n.penalize(pid, 50)
			return
		}
		if len(blocks) == 0 {
			return
		}
		rewound := false
		for i := range blocks {
			if blocks[i].Header.Height != fromH+uint64(i) {
				n.penalize(pid, 50)
				return
			}
			if err := n.checkPoW(&blocks[i].Header); err != nil {
				if n.ctx.Err() == nil {
					n.penalize(pid, 100)
				}
				return
			}
			err := n.store.ApplyBlock(&blocks[i], n.cfg.BlockReward)
			if errors.Is(err, storage.ErrDuplicateBlock) {
				continue
			}
			if errors.Is(err, storage.ErrInvalidChainLink) && fromH > 1 && !hasRewound {
				// Deeper fork than 16 blocks: rewind to 1 at most once per sync session.
				fromH = 1
				hasRewound = true
				rewound = true
				break
			}
			if err != nil {
				n.penalize(pid, 50)
				return
			}
			n.blocksReceived.Add(1)
			n.pool.RemoveConfirmed(blocks[i].Transactions)
			n.pool.Revalidate(n.store)
			n.notifyBlock(&blocks[i])
		}
		if !rewound {
			nextH := fromH + uint64(len(blocks))
			if nextH <= fromH {
				return
			}
			fromH = nextH
		}
	}
}

func (n *Node) encodeStatus() []byte {
	h, hash := n.store.Tip()
	w := n.store.TipWork()
	buf := make([]byte, 8+32+32)
	binary.LittleEndian.PutUint64(buf[:8], h)
	copy(buf[8:40], hash[:])
	w.FillBytes(buf[40:72])
	return buf
}

func decodeStatus(b []byte) (uint64, types.Hash, *big.Int, error) {
	if len(b) != 72 {
		return 0, types.Hash{}, nil, errors.New("p2p: invalid status length")
	}
	h := binary.LittleEndian.Uint64(b[:8])
	var hash types.Hash
	copy(hash[:], b[8:40])
	w := new(big.Int).SetBytes(b[40:72])
	return h, hash, w, nil
}

func (n *Node) encodeBlocksBatch(fromH uint64, limit uint32) []byte {
	var items [][]byte
	totalLen := 4
	for i := uint32(0); i < limit; i++ {
		blk, err := n.store.GetBlockByHeight(fromH + uint64(i))
		if err != nil {
			break
		}
		raw := blk.MarshalCanonical()
		if len(items) > 0 && totalLen+4+len(raw) > maxP2PMsgSize-1 {
			break
		}
		items = append(items, raw)
		totalLen += 4 + len(raw)
	}
	buf := make([]byte, 4, totalLen)
	binary.LittleEndian.PutUint32(buf[:4], uint32(len(items)))
	var lbuf [4]byte
	for _, it := range items {
		binary.LittleEndian.PutUint32(lbuf[:], uint32(len(it)))
		buf = append(buf, lbuf[:]...)
		buf = append(buf, it...)
	}
	return buf
}

func decodeBlocksBatch(b []byte) ([]types.Block, error) {
	if len(b) < 4 {
		return nil, errors.New("p2p: truncated blocks batch")
	}
	count := binary.LittleEndian.Uint32(b[:4])
	// Each block entry requires at least 4 bytes for its length prefix plus >=1 byte of payload.
	if uint64(count)*5 > uint64(len(b)-4) {
		return nil, errors.New("p2p: batch count exceeds payload size")
	}
	off := 4
	out := make([]types.Block, 0, count)
	for i := uint32(0); i < count; i++ {
		if off+4 > len(b) {
			return nil, errors.New("p2p: truncated block length")
		}
		sz := int(binary.LittleEndian.Uint32(b[off : off+4]))
		off += 4
		if sz <= 0 || off+sz > len(b) {
			return nil, errors.New("p2p: invalid block length")
		}
		var blk types.Block
		if err := blk.UnmarshalCanonical(b[off : off+sz]); err != nil {
			return nil, err
		}
		off += sz
		out = append(out, blk)
	}
	if off != len(b) {
		return nil, errors.New("p2p: trailing bytes in blocks batch")
	}
	return out, nil
}

func writeFrame(w io.Writer, msgType byte, payload []byte) error {
	if len(payload)+1 > maxP2PMsgSize {
		return errors.New("p2p: frame too large")
	}
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[:4], uint32(1+len(payload)))
	hdr[4] = msgType
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return 0, nil, err
	}
	sz := binary.BigEndian.Uint32(lenBuf[:])
	if sz == 0 || sz > maxP2PMsgSize {
		return 0, nil, fmt.Errorf("p2p: invalid frame size %d", sz)
	}
	buf := make([]byte, sz)
	if _, err := io.ReadFull(io.LimitReader(r, int64(sz)), buf); err != nil {
		return 0, nil, err
	}
	return buf[0], buf[1:], nil
}

const maxBanEntries = 4096

func (n *Node) penalize(pid peer.ID, pts int) {
	now := time.Now()
	n.mu.Lock()
	if len(n.banScores) >= maxBanEntries {
		for k, exp := range n.banned {
			if now.After(exp) {
				delete(n.banned, k)
				delete(n.banScores, k)
			}
		}
		if len(n.banScores) >= maxBanEntries {
			clear(n.banScores)
		}
	}
	n.banScores[pid] += pts
	shouldBan := n.banScores[pid] >= banThreshold
	if shouldBan {
		n.banned[pid] = now.Add(banDuration)
	}
	n.mu.Unlock()
	if shouldBan {
		_ = n.host.Network().ClosePeer(pid)
	}
}

func (n *Node) isBanned(pid peer.ID) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	exp, ok := n.banned[pid]
	if !ok {
		return false
	}
	if time.Now().After(exp) {
		delete(n.banned, pid)
		delete(n.banScores, pid)
		return false
	}
	return true
}
