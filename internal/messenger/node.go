package messenger

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/multiformats/go-multiaddr"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

// Separate P2P protocol ID from the L1 chain protocol.
const ProtocolID = protocol.ID("/rosaria/messenger/1.0.0")

const (
	maxMsgSize         = 4 * 1024 * 1024
	maxRelayTotalBytes = 64 * 1024 * 1024
	streamDeadline     = 10 * time.Second
	defaultTTL         = 24 * time.Hour
	maxRelayTTL        = 7 * 24 * time.Hour
	maxInboxPerPubKey  = 256
	maxRelayRecipients = 4096
	maxLocalInbox      = 4096
)

const (
	cmdDeliver byte = 1 // direct or relay store
	cmdFetch   byte = 2 // authenticated fetch from relay
	cmdAck     byte = 3
	cmdBatch   byte = 4
)

var (
	ErrUnauthorizedFetch = errors.New("messenger: unauthorized relay fetch")
	ErrExpiredEnvelope   = errors.New("messenger: envelope expired or exceeds max TTL")
)

// DecryptedMessage is a verified, deduplicated message delivered to the local user.
type DecryptedMessage struct {
	MsgID      [32]byte
	SenderPub  [crypto.PubKeySize]byte
	Kind       uint8
	GroupID    [32]byte
	Body       []byte
	ReceivedAt time.Time
}

// Config configures a messenger peer / optional store-and-forward relay.
type Config struct {
	ListenAddrs []string
	Identity    *secp256k1.PrivateKey
	EnableRelay bool
	EnableNAT   bool
	MaxRelayTTL time.Duration
	DefaultTTL  time.Duration
	OnMessage   func(DecryptedMessage)
}

// Node runs the off-chain E2EE messenger over its own libp2p host.
type Node struct {
	ctx    context.Context
	cancel context.CancelFunc
	host   host.Host
	cfg    Config
	idPub  [crypto.PubKeySize]byte

	mu         sync.Mutex
	inbox      []DecryptedMessage
	seen       map[[32]byte]struct{}
	relay      map[[crypto.PubKeySize]byte][]Envelope
	relayBytes int64
}

// NewNode starts a messenger libp2p node (separate from L1 chain P2P).
func NewNode(parentCtx context.Context, cfg Config) (*Node, error) {
	if cfg.Identity == nil {
		priv, _, err := crypto.GenerateKey()
		if err != nil {
			return nil, err
		}
		cfg.Identity = priv
	}
	if cfg.MaxRelayTTL <= 0 {
		cfg.MaxRelayTTL = maxRelayTTL
	}
	if cfg.DefaultTTL <= 0 {
		cfg.DefaultTTL = defaultTTL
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
		return nil, err
	}
	ctx, cancel := context.WithCancel(parentCtx)
	n := &Node{
		ctx:    ctx,
		cancel: cancel,
		host:   h,
		cfg:    cfg,
		idPub:  crypto.PubKeyCompressed(cfg.Identity),
		seen:   make(map[[32]byte]struct{}),
		relay:  make(map[[crypto.PubKeySize]byte][]Envelope),
	}
	h.SetStreamHandler(ProtocolID, n.handleStream)
	return n, nil
}

func (n *Node) Close() error {
	n.cancel()
	return n.host.Close()
}

func (n *Node) PubKey() [crypto.PubKeySize]byte {
	return n.idPub
}

func (n *Node) Addrs() []string {
	addrs := n.host.Addrs()
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, fmt.Sprintf("%s/p2p/%s", a.String(), n.host.ID().String()))
	}
	return out
}

func (n *Node) ConnectAddr(ctx context.Context, maddr string) (peer.ID, error) {
	ma, err := multiaddr.NewMultiaddr(maddr)
	if err != nil {
		return "", err
	}
	info, err := peer.AddrInfoFromP2pAddr(ma)
	if err != nil {
		return "", err
	}
	if err := n.host.Connect(ctx, *info); err != nil {
		return "", err
	}
	return info.ID, nil
}

// Inbox returns all decrypted, deduplicated messages received by this node.
func (n *Node) Inbox() []DecryptedMessage {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]DecryptedMessage, len(n.inbox))
	copy(out, n.inbox)
	return out
}

// SendDirect encrypts body and delivers it to a peer (either directly or to a user-selected relay).
func (n *Node) SendDirect(ctx context.Context, targetMaddr string, recipientPub [crypto.PubKeySize]byte, kind uint8, groupID [32]byte, body []byte) ([32]byte, error) {
	env, err := EncryptEnvelope(n.cfg.Identity, recipientPub, kind, groupID, body, n.cfg.DefaultTTL)
	if err != nil {
		return [32]byte{}, err
	}
	if err := n.SendEnvelope(ctx, targetMaddr, env); err != nil {
		return [32]byte{}, err
	}
	return env.MsgID, nil
}

// SendEnvelope sends an already encrypted Envelope to targetMaddr.
func (n *Node) SendEnvelope(ctx context.Context, targetMaddr string, env Envelope) error {
	pid, err := n.ConnectAddr(ctx, targetMaddr)
	if err != nil {
		return err
	}
	s, err := n.host.NewStream(ctx, pid, ProtocolID)
	if err != nil {
		return err
	}
	defer s.Close()
	_ = s.SetDeadline(time.Now().Add(streamDeadline))

	payload, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if err := writePacket(s, cmdDeliver, payload); err != nil {
		return err
	}
	typ, resp, err := readPacket(s)
	if err != nil || typ != cmdAck || string(resp) != "ok" {
		return fmt.Errorf("messenger: delivery rejected (%v, %q)", err, string(resp))
	}
	return nil
}

type fetchReq struct {
	PubKey    [crypto.PubKeySize]byte    `json:"pubkey"`
	Timestamp int64                      `json:"timestamp"`
	Sig       [crypto.SignatureSize]byte `json:"sig"`
}

// FetchFromRelay authenticates with Schnorr signature and retrieves stored envelopes for this node.
func (n *Node) FetchFromRelay(ctx context.Context, relayMaddr string) (int, error) {
	pid, err := n.ConnectAddr(ctx, relayMaddr)
	if err != nil {
		return 0, err
	}
	s, err := n.host.NewStream(ctx, pid, ProtocolID)
	if err != nil {
		return 0, err
	}
	defer s.Close()
	_ = s.SetDeadline(time.Now().Add(streamDeadline))

	ts := time.Now().Unix()
	var tsBuf [8]byte
	binary.LittleEndian.PutUint64(tsBuf[:], uint64(ts))
	challenge := crypto.TaggedHash("RosariaConnect/Messenger/v1/fetch", n.idPub[:], tsBuf[:])
	sig, err := crypto.Sign(n.cfg.Identity, challenge)
	if err != nil {
		return 0, err
	}
	reqBytes, err := json.Marshal(fetchReq{PubKey: n.idPub, Timestamp: ts, Sig: sig})
	if err != nil {
		return 0, err
	}
	if err := writePacket(s, cmdFetch, reqBytes); err != nil {
		return 0, err
	}
	typ, resp, err := readPacket(s)
	if err != nil {
		return 0, err
	}
	if typ != cmdBatch {
		return 0, ErrUnauthorizedFetch
	}
	var envs []Envelope
	if err := json.Unmarshal(resp, &envs); err != nil {
		return 0, err
	}
	added := 0
	for _, env := range envs {
		if env.RecipientPub != n.idPub {
			continue
		}
		if n.acceptEnvelope(env) {
			added++
		}
	}
	return added, nil
}

func (n *Node) handleStream(s network.Stream) {
	defer s.Close()
	_ = s.SetDeadline(time.Now().Add(streamDeadline))

	typ, payload, err := readPacket(s)
	if err != nil {
		return
	}
	switch typ {
	case cmdDeliver:
		if len(payload) > maxMsgSize-64 {
			_ = writePacket(s, cmdAck, []byte("toolarge"))
			return
		}
		var env Envelope
		if err := json.Unmarshal(payload, &env); err != nil {
			_ = writePacket(s, cmdAck, []byte("bad"))
			return
		}
		now := time.Now()
		if env.ExpiresAt <= now.Unix() || time.Unix(env.ExpiresAt, 0).Sub(now) > n.cfg.MaxRelayTTL {
			_ = writePacket(s, cmdAck, []byte("ttl"))
			return
		}
		if env.RecipientPub == n.idPub {
			n.acceptEnvelope(env)
			_ = writePacket(s, cmdAck, []byte("ok"))
			return
		}
		if n.cfg.EnableRelay {
			if !n.storeForRelay(env) {
				_ = writePacket(s, cmdAck, []byte("full"))
				return
			}
			_ = writePacket(s, cmdAck, []byte("ok"))
			return
		}
		_ = writePacket(s, cmdAck, []byte("norelay"))

	case cmdFetch:
		if !n.cfg.EnableRelay {
			_ = writePacket(s, cmdAck, []byte("norelay"))
			return
		}
		var req fetchReq
		if err := json.Unmarshal(payload, &req); err != nil {
			_ = writePacket(s, cmdAck, []byte("bad"))
			return
		}
		now := time.Now().Unix()
		if req.Timestamp < now-300 || req.Timestamp > now+300 {
			_ = writePacket(s, cmdAck, []byte("stale"))
			return
		}
		var tsBuf [8]byte
		binary.LittleEndian.PutUint64(tsBuf[:], uint64(req.Timestamp))
		challenge := crypto.TaggedHash("RosariaConnect/Messenger/v1/fetch", req.PubKey[:], tsBuf[:])
		if err := crypto.Verify(req.PubKey, challenge, req.Sig); err != nil {
			_ = writePacket(s, cmdAck, []byte("unauth"))
			return
		}
		envs, out := n.popRelayBatch(req.PubKey, now, maxMsgSize-64)
		if err := writePacket(s, cmdBatch, out); err != nil && len(envs) > 0 {
			n.restoreRelay(req.PubKey, envs)
		}
	}
}

func (n *Node) acceptEnvelope(env Envelope) bool {
	sender, kind, gid, body, err := DecryptEnvelope(n.cfg.Identity, env)
	if err != nil {
		return false
	}
	msg := DecryptedMessage{
		MsgID:      env.MsgID,
		SenderPub:  sender,
		Kind:       kind,
		GroupID:    gid,
		Body:       body,
		ReceivedAt: time.Now(),
	}
	n.mu.Lock()
	if _, dup := n.seen[env.MsgID]; dup {
		n.mu.Unlock()
		return false
	}
	if len(n.seen) >= 10000 {
		clear(n.seen)
	}
	n.seen[env.MsgID] = struct{}{}
	if len(n.inbox) >= maxLocalInbox {
		n.inbox = n.inbox[1:]
	}
	n.inbox = append(n.inbox, msg)
	cb := n.cfg.OnMessage
	n.mu.Unlock()
	if cb != nil {
		cb(msg)
	}
	return true
}

func envelopeApproxSize(e Envelope) int64 {
	return int64(len(e.Ciphertext))*4/3 + 512
}

func (n *Node) pruneExpiredRelayLocked(now int64) {
	for k, list := range n.relay {
		kept := list[:0]
		for _, e := range list {
			if e.ExpiresAt > now {
				kept = append(kept, e)
			} else {
				n.relayBytes -= envelopeApproxSize(e)
			}
		}
		if len(kept) == 0 {
			delete(n.relay, k)
		} else {
			n.relay[k] = kept
		}
	}
	if n.relayBytes < 0 {
		n.relayBytes = 0
	}
}

func (n *Node) storeForRelay(env Envelope) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now().Unix()
	envSz := envelopeApproxSize(env)
	if n.relayBytes+envSz > maxRelayTotalBytes || (len(n.relay) >= maxRelayRecipients && n.relay[env.RecipientPub] == nil) {
		n.pruneExpiredRelayLocked(now)
	}
	if _, exists := n.relay[env.RecipientPub]; !exists && len(n.relay) >= maxRelayRecipients {
		return false
	}
	q := n.relay[env.RecipientPub]
	// Prune expired entries first and deduplicate.
	filtered := q[:0]
	dup := false
	for _, e := range q {
		if e.ExpiresAt > now {
			if e.MsgID == env.MsgID {
				dup = true
			}
			filtered = append(filtered, e)
		} else {
			n.relayBytes -= envelopeApproxSize(e)
		}
	}
	if n.relayBytes < 0 {
		n.relayBytes = 0
	}
	if dup {
		n.relay[env.RecipientPub] = filtered
		return true
	}
	if len(filtered) >= maxInboxPerPubKey {
		n.relayBytes -= envelopeApproxSize(filtered[0])
		if n.relayBytes < 0 {
			n.relayBytes = 0
		}
		filtered = filtered[1:]
	}
	if n.relayBytes+envSz > maxRelayTotalBytes {
		n.relay[env.RecipientPub] = filtered
		return false
	}
	filtered = append(filtered, env)
	n.relay[env.RecipientPub] = filtered
	n.relayBytes += envSz
	return true
}

// popRelayBatch pops up to maxBytes of JSON-encoded valid envelopes without dropping
// remaining queued envelopes when a recipient has multiple large attachments waiting.
func (n *Node) popRelayBatch(pub [crypto.PubKeySize]byte, now int64, maxBytes int) ([]Envelope, []byte) {
	n.mu.Lock()
	defer n.mu.Unlock()
	q := n.relay[pub]
	var valid []Envelope
	for _, e := range q {
		if e.ExpiresAt > now {
			valid = append(valid, e)
		} else {
			n.relayBytes -= envelopeApproxSize(e)
		}
	}
	if n.relayBytes < 0 {
		n.relayBytes = 0
	}
	if len(valid) == 0 {
		delete(n.relay, pub)
		return nil, []byte("[]")
	}
	var batch []Envelope
	var rest []Envelope
	size := 2 // "[]"
	for i, e := range valid {
		eb, err := json.Marshal(e)
		if err != nil {
			n.relayBytes -= envelopeApproxSize(e)
			continue
		}
		// Drop any single poison-pill envelope that cannot fit inside a single batch frame.
		if 2+len(eb) > maxBytes {
			n.relayBytes -= envelopeApproxSize(e)
			continue
		}
		extra := len(eb)
		if len(batch) > 0 {
			extra++ // comma
		}
		if len(batch) > 0 && size+extra > maxBytes {
			rest = valid[i:]
			break
		}
		batch = append(batch, e)
		n.relayBytes -= envelopeApproxSize(e)
		size += extra
	}
	if n.relayBytes < 0 {
		n.relayBytes = 0
	}
	if len(rest) == 0 {
		delete(n.relay, pub)
	} else {
		n.relay[pub] = rest
	}
	out, _ := json.Marshal(batch)
	return batch, out
}

func (n *Node) restoreRelay(pub [crypto.PubKeySize]byte, envs []Envelope) {
	n.mu.Lock()
	defer n.mu.Unlock()
	cur := n.relay[pub]
	merged := append(append([]Envelope(nil), envs...), cur...)
	for _, e := range envs {
		n.relayBytes += envelopeApproxSize(e)
	}
	for len(merged) > maxInboxPerPubKey {
		n.relayBytes -= envelopeApproxSize(merged[0])
		merged = merged[1:]
	}
	if n.relayBytes < 0 {
		n.relayBytes = 0
	}
	n.relay[pub] = merged
}

func writePacket(w io.Writer, cmd byte, payload []byte) error {
	if len(payload)+1 > maxMsgSize {
		return ErrTooLarge
	}
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[:4], uint32(1+len(payload)))
	hdr[4] = cmd
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

func readPacket(r io.Reader) (byte, []byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return 0, nil, err
	}
	sz := binary.BigEndian.Uint32(lenBuf[:])
	if sz == 0 || sz > maxMsgSize {
		return 0, nil, errors.New("messenger: invalid packet size")
	}
	buf := make([]byte, sz)
	if _, err := io.ReadFull(io.LimitReader(r, int64(sz)), buf); err != nil {
		return 0, nil, err
	}
	return buf[0], buf[1:], nil
}
