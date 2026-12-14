// Package mobile exposes a gomobile-compatible pure-Go facade over RosariaConnect wallet
// for Android (ARM64) and iOS/macOS clients without cgo or background mining.
package mobile

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/economics"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/messenger"
	"github.com/vavassxx/rosariaconnect/internal/p2p"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/tunnel"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

// NewSeed generates a 256-bit seed with a 4-byte SHA-256 checksum encoded as hex.
func NewSeed() (string, error) {
	return wallet.NewSeed()
}

// CreateEncryptedWallet creates an Argon2id + AES-256-GCM encrypted wallet backup from seedHex.
func CreateEncryptedWallet(seedHex, passphrase string, networkID int64) ([]byte, error) {
	if networkID <= 0 {
		return nil, errors.New("mobile: invalid networkID")
	}
	w, err := wallet.New(seedHex, uint32(networkID))
	if err != nil {
		return nil, err
	}
	return w.ExportBackup(passphrase)
}

// PrimaryAddress decrypts backupJSON and returns the primary 33-byte compressed pubkey hex.
func PrimaryAddress(backupJSON []byte, passphrase string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	pub := w.PrimaryAddress()
	return hex.EncodeToString(pub[:]), nil
}

// SummaryJSON decrypts backupJSON and returns wallet metadata/network identity as JSON.
func SummaryJSON(backupJSON []byte, passphrase string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(w.Summary())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// SyncSummaryJSON opens the local chain SQLite DB, syncs wallet state, and returns updated Summary JSON.
func SyncSummaryJSON(backupJSON []byte, passphrase, chainDBPath string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	st, err := storage.OpenNetwork(chainDBPath, w.Summary().NetworkID)
	if err != nil {
		return "", err
	}
	defer st.Close()
	if err := w.Sync(st, nil); err != nil {
		return "", err
	}
	b, err := json.Marshal(w.Summary())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CreateTransferHex syncs with chainDBPath and builds a signed canonical TRANSFER transaction hex.
func CreateTransferHex(backupJSON []byte, passphrase, toPubHex string, amount, fee int64, chainDBPath string) (string, error) {
	if amount <= 0 || fee < 0 {
		return "", errors.New("mobile: invalid amount or fee")
	}
	toPub, err := crypto.ParsePubKeyHex(toPubHex)
	if err != nil {
		return "", err
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	st, err := storage.OpenNetwork(chainDBPath, w.Summary().NetworkID)
	if err != nil {
		return "", err
	}
	defer st.Close()
	if err := w.Sync(st, nil); err != nil {
		return "", err
	}
	tx, err := w.CreateTransfer(toPub, uint64(amount), uint64(fee))
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(tx.MarshalCanonical()), nil
}

// CreateBurnHex syncs with chainDBPath and builds a signed canonical BURN transaction hex.
func CreateBurnHex(backupJSON []byte, passphrase string, amount, fee int64, memo, chainDBPath string) (string, error) {
	if amount <= 0 || fee < 0 {
		return "", errors.New("mobile: invalid amount or fee")
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	st, err := storage.OpenNetwork(chainDBPath, w.Summary().NetworkID)
	if err != nil {
		return "", err
	}
	defer st.Close()
	if err := w.Sync(st, nil); err != nil {
		return "", err
	}
	tx, err := w.CreateBurn(uint64(amount), uint64(fee), memo)
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(tx.MarshalCanonical()), nil
}

// ValidateAddress checks whether pubHex is a valid 33-byte compressed secp256k1 public key.
func ValidateAddress(pubHex string) error {
	_, err := crypto.ParsePubKeyHex(pubHex)
	return err
}

// MineNextBlock explicitly mines a single block on chainDBPath for the wallet's primary address.
// Uses Argon2id for devnet (NetworkTestnet) and sha256d for regtest.
func MineNextBlock(backupJSON []byte, passphrase, chainDBPath string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	netID := w.Summary().NetworkID
	st, err := storage.OpenNetwork(chainDBPath, netID)
	if err != nil {
		return "", err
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
		return "", err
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

	txs := []types.Tx{cb}
	txids := []types.Hash{cb.TxID()}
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
		Transactions: txs,
	}

	start := time.Now()
	if err := pow.SolveContext(context.Background(), &blk.Header, powFn, pow.WorkerConfig{
		Threads:       1,
		ThrottlePause: 2 * time.Millisecond,
	}); err != nil {
		return "", err
	}
	elapsedMs := time.Since(start).Milliseconds()

	if err := st.ApplyBlock(&blk, subsidy); err != nil {
		return "", err
	}
	if err := w.Sync(st, nil); err != nil {
		return "", err
	}

	blkHash := blk.Header.Hash()
	state := st.StateHash()
	res, err := json.Marshal(map[string]any{
		"height":     blk.Header.Height,
		"hash":       hex.EncodeToString(blkHash[:]),
		"nonce":      blk.Header.Nonce,
		"elapsed_ms": elapsedMs,
		"state_hash": hex.EncodeToString(state[:]),
		"balance":    w.Summary().Balance,
	})
	if err != nil {
		return "", err
	}
	return string(res), nil
}

// RemoteNetworkInfoJSON queries GetNetworkInfo on a remote Core API node.
func RemoteNetworkInfoJSON(endpoint, token string) (string, error) {
	info, err := rosaria.NewClient(endpoint, token).GetNetworkInfo(context.Background())
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(info)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// RemoteSubmitTx submits a signed canonical transaction hex to a remote Core API node.
func RemoteSubmitTx(endpoint, token, txHex string) (string, error) {
	return rosaria.NewClient(endpoint, token).SubmitTransaction(context.Background(), txHex)
}

// RemoteEstimateFee estimates the transaction fee in base units for targetWeight bytes.
func RemoteEstimateFee(endpoint, token string, targetWeight int64) (int64, error) {
	if targetWeight <= 0 {
		targetWeight = 350
	}
	fee, err := rosaria.NewClient(endpoint, token).EstimateFee(context.Background(), uint64(targetWeight))
	if err != nil {
		return 0, err
	}
	return int64(fee), nil
}

// MessengerPubKey returns the 33-byte compressed public key used by the off-chain E2EE messenger.
func MessengerPubKey(backupJSON []byte, passphrase string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	_, pub, err := w.DeriveMessengerKey()
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(pub[:]), nil
}

// SendEncryptedViaRelay encrypts text and sends it off-chain to recipientPubHex via relayMaddr.
func SendEncryptedViaRelay(backupJSON []byte, passphrase, relayMaddr, recipientPubHex, text string) (string, error) {
	if text == "" {
		return "", errors.New("mobile: message text must not be empty")
	}
	recPub, err := crypto.ParsePubKeyHex(recipientPubHex)
	if err != nil {
		return "", err
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	priv, _, err := w.DeriveMessengerKey()
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	node, err := messenger.NewNode(ctx, messenger.Config{Identity: priv})
	if err != nil {
		return "", err
	}
	defer node.Close()

	msgID, err := node.SendDirect(ctx, relayMaddr, recPub, messenger.MsgKindText, [32]byte{}, []byte(text))
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(msgID[:]), nil
}

// FetchMessagesFromRelay retrieves and decrypts pending E2EE messages from relayMaddr as JSON.
func FetchMessagesFromRelay(backupJSON []byte, passphrase, relayMaddr string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	priv, _, err := w.DeriveMessengerKey()
	if err != nil {
		return "", err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	node, err := messenger.NewNode(ctx, messenger.Config{Identity: priv})
	if err != nil {
		return "", err
	}
	defer node.Close()

	if _, err := node.FetchFromRelay(ctx, relayMaddr); err != nil {
		return "", err
	}
	inbox := node.Inbox()
	type viewMsg struct {
		MsgID      string `json:"msg_id"`
		SenderPub  string `json:"sender_pub"`
		Text       string `json:"text"`
		ReceivedAt int64  `json:"received_at"`
	}
	out := make([]viewMsg, len(inbox))
	for i, m := range inbox {
		out[i] = viewMsg{
			MsgID:      hex.EncodeToString(m.MsgID[:]),
			SenderPub:  hex.EncodeToString(m.SenderPub[:]),
			Text:       string(m.Body),
			ReceivedAt: m.ReceivedAt.Unix(),
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

type nodeRelayHandle struct {
	cancel     context.CancelFunc
	store      *storage.Store
	p2p        *p2p.Node
	relay      *messenger.Node
	p2pTun     *tunnel.Tunnel
	relayTun   *tunnel.Tunnel
	tunnelMode string
}

var (
	nodeMu     sync.Mutex
	activeNode *nodeRelayHandle
)

func extractLocalPortAndPeer(addrs []string) (port string, peerID string) {
	for _, a := range addrs {
		parts := strings.Split(a, "/")
		var p, pid string
		for i := 0; i+1 < len(parts); i++ {
			if parts[i] == "tcp" && p == "" {
				p = parts[i+1]
			}
			if parts[i] == "p2p" && pid == "" {
				pid = parts[i+1]
			}
		}
		if p != "" && pid != "" {
			return p, pid
		}
	}
	return "", ""
}

// StartNodeAndRelay starts a persistent L1 P2P full node and an E2EE messenger relay with CGNAT tunneling.
func StartNodeAndRelay(backupJSON []byte, passphrase, chainDBPath, listenP2P, listenRelay, bootstrapCSV, tunnelMode string) (string, error) {
	nodeMu.Lock()
	defer nodeMu.Unlock()
	if activeNode != nil {
		return nodeRelayStatusLocked(), nil
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	priv, _, err := w.DeriveMessengerKey()
	if err != nil {
		return "", err
	}
	netID := w.Summary().NetworkID
	st, err := storage.OpenNetwork(chainDBPath, netID)
	if err != nil {
		return "", err
	}

	powFn := pow.HashSHA256d
	if netID == types.NetworkTestnet {
		powFn = pow.HashArgon2id
	}
	if strings.TrimSpace(listenP2P) == "" {
		listenP2P = "/ip4/0.0.0.0/tcp/19777"
	}
	if strings.TrimSpace(listenRelay) == "" {
		listenRelay = "/ip4/0.0.0.0/tcp/19888"
	}
	var peers []string
	for _, s := range strings.Split(bootstrapCSV, ",") {
		if t := strings.TrimSpace(s); t != "" {
			peers = append(peers, t)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	pool := mempool.New(mempool.DefaultConfig())
	p2pNode, err := p2p.NewNode(ctx, p2p.Config{
		NetworkID:   netID,
		ListenAddrs: []string{listenP2P},
		Bootstrap:   peers,
		BlockReward: ledger.RegtestBlockReward,
		PoWFunc:     powFn,
		EnableNAT:   true,
	}, st, pool)
	if err != nil {
		cancel()
		_ = st.Close()
		return "", err
	}

	relayNode, err := messenger.NewNode(ctx, messenger.Config{
		ListenAddrs: []string{listenRelay},
		Identity:    priv,
		EnableRelay: true,
		EnableNAT:   true,
	})
	if err != nil {
		_ = p2pNode.Close()
		cancel()
		_ = st.Close()
		return "", err
	}

	var p2pTun, relayTun *tunnel.Tunnel
	if mode := strings.ToLower(strings.TrimSpace(tunnelMode)); mode != "" && mode != tunnel.ModeNone {
		if p2pPort, _ := extractLocalPortAndPeer(p2pNode.Addrs()); p2pPort != "" {
			if t, err := tunnel.Start(ctx, mode, "", "127.0.0.1:"+p2pPort); err == nil {
				p2pTun = t
			}
		}
		if relayPort, _ := extractLocalPortAndPeer(relayNode.Addrs()); relayPort != "" {
			if t, err := tunnel.Start(ctx, mode, "", "127.0.0.1:"+relayPort); err == nil {
				relayTun = t
			}
		}
	}

	activeNode = &nodeRelayHandle{
		cancel:     cancel,
		store:      st,
		p2p:        p2pNode,
		relay:      relayNode,
		p2pTun:     p2pTun,
		relayTun:   relayTun,
		tunnelMode: tunnelMode,
	}
	return nodeRelayStatusLocked(), nil
}

// StopNodeAndRelay stops the active full node, messenger relay, and CGNAT tunnels if running.
func StopNodeAndRelay() error {
	nodeMu.Lock()
	h := activeNode
	activeNode = nil
	nodeMu.Unlock()
	if h == nil {
		return nil
	}
	if h.p2pTun != nil {
		h.p2pTun.Close()
	}
	if h.relayTun != nil {
		h.relayTun.Close()
	}
	h.cancel()
	if h.relay != nil {
		_ = h.relay.Close()
	}
	if h.p2p != nil {
		_ = h.p2p.Close()
	}
	if h.store != nil {
		_ = h.store.Close()
	}
	return nil
}

// NodeAndRelayStatusJSON returns the live status and reachable multiaddrs of the embedded node+relay.
func NodeAndRelayStatusJSON() (string, error) {
	nodeMu.Lock()
	defer nodeMu.Unlock()
	return nodeRelayStatusLocked(), nil
}

func formatPublicMultiaddr(tun *tunnel.Tunnel, localAddrs []string) string {
	host, port := tun.PublicAddr()
	if host == "" || port <= 0 {
		return ""
	}
	_, pid := extractLocalPortAndPeer(localAddrs)
	if pid == "" {
		return fmt.Sprintf("/dns4/%s/tcp/%d", host, port)
	}
	return fmt.Sprintf("/dns4/%s/tcp/%d/p2p/%s", host, port, pid)
}

func nodeRelayStatusLocked() string {
	if activeNode == nil {
		b, _ := json.Marshal(map[string]any{"running": false})
		return string(b)
	}
	m := activeNode.p2p.Metrics()
	p2pAddrs := activeNode.p2p.Addrs()
	relayAddrs := activeNode.relay.Addrs()
	b, _ := json.Marshal(map[string]any{
		"running":           true,
		"tunnel_mode":       activeNode.tunnelMode,
		"public_p2p_addr":   formatPublicMultiaddr(activeNode.p2pTun, p2pAddrs),
		"public_relay_addr": formatPublicMultiaddr(activeNode.relayTun, relayAddrs),
		"p2p_addrs":         p2pAddrs,
		"relay_addrs":       relayAddrs,
		"peers_count":       m.PeersCount,
		"tip_height":        m.TipHeight,
		"utxo_count":        m.UTXOCount,
		"mempool_size":      m.MempoolSize,
		"blocks_received":   m.BlocksReceived,
		"txs_received":      m.TxsReceived,
	})
	return string(b)
}
