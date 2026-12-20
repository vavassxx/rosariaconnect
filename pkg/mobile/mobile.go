// Package mobile exposes a gomobile-compatible pure-Go facade over RosariaConnect wallet
// for Android (ARM64) and iOS/macOS clients without cgo or background mining.
package mobile

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/api"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/discovery"
	"github.com/vavassxx/rosariaconnect/internal/economics"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/messenger"
	"github.com/vavassxx/rosariaconnect/internal/p2p"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/uri"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
	"github.com/vavassxx/rosariaconnect/internal/weight"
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

// withLocalStore runs fn against the running embedded node's store when matching netID,
// avoiding dual SQLite handles and chain-state drift. Otherwise it opens chainDBPath.
func withLocalStore(chainDBPath string, netID uint32, fn func(*storage.Store) error) error {
	nodeMu.Lock()
	var liveStore *storage.Store
	if activeNode != nil && activeNode.store != nil && activeNode.netID == netID {
		liveStore = activeNode.store
	}
	nodeMu.Unlock()
	if liveStore != nil {
		return fn(liveStore)
	}
	st, err := storage.OpenNetwork(chainDBPath, netID)
	if err != nil {
		return err
	}
	defer st.Close()
	return fn(st)
}

// SyncSummaryJSON opens the local chain SQLite DB (or active embedded node store),
// syncs wallet state, and returns updated Summary JSON.
func SyncSummaryJSON(backupJSON []byte, passphrase, chainDBPath string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	if err := withLocalStore(chainDBPath, w.Summary().NetworkID, func(st *storage.Store) error {
		return w.Sync(st, nil)
	}); err != nil {
		return "", err
	}
	b, err := json.Marshal(w.Summary())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CreateTransferHex syncs with chainDBPath (or active embedded node) and builds a signed canonical TRANSFER transaction hex.
// When fee == 0, the exact weight-based network minimum fee is calculated automatically.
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
	if err := withLocalStore(chainDBPath, w.Summary().NetworkID, func(st *storage.Store) error {
		return w.Sync(st, nil)
	}); err != nil {
		return "", err
	}
	var tx types.Tx
	if fee == 0 {
		tx, _, err = w.CreateTransferAuto(toPub, uint64(amount), 0, 0)
	} else {
		tx, err = w.CreateTransfer(toPub, uint64(amount), uint64(fee))
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(tx.MarshalCanonical()), nil
}

// CreateBurnHex syncs with chainDBPath (or active embedded node) and builds a signed canonical BURN transaction hex.
// When fee == 0, the exact weight-based network minimum fee is calculated automatically.
func CreateBurnHex(backupJSON []byte, passphrase string, amount, fee int64, memo, chainDBPath string) (string, error) {
	if amount <= 0 || fee < 0 {
		return "", errors.New("mobile: invalid amount or fee")
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	if err := withLocalStore(chainDBPath, w.Summary().NetworkID, func(st *storage.Store) error {
		return w.Sync(st, nil)
	}); err != nil {
		return "", err
	}
	var tx types.Tx
	if fee == 0 {
		tx, _, err = w.CreateBurnAuto(uint64(amount), memo, 0, 0)
	} else {
		tx, err = w.CreateBurn(uint64(amount), uint64(fee), memo)
	}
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

// MineNextBlock explicitly mines a single block for the wallet's primary address.
// On devnet/mainnet, mining is rejected unless an embedded P2P node is running and connected
// to at least one peer, preventing isolated offline forks and node/wallet state drift.
func MineNextBlock(backupJSON []byte, passphrase, chainDBPath string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	netID := w.Summary().NetworkID

	nodeMu.Lock()
	var liveStore *storage.Store
	var pool *mempool.Pool
	var broadcaster *p2p.Node
	var apiSrv *api.Server
	if activeNode != nil && activeNode.store != nil && activeNode.netID == netID {
		liveStore = activeNode.store
		pool = activeNode.pool
		broadcaster = activeNode.p2p
		apiSrv = activeNode.apiSrv
	}
	nodeMu.Unlock()

	if netID != types.NetworkRegtest {
		if broadcaster == nil || liveStore == nil {
			return "", errors.New("mobile: mining requires an active embedded P2P node connected to the network")
		}
		if broadcaster.Metrics().PeersCount == 0 {
			return "", errors.New("mobile: cannot mine offline — connect embedded node to at least 1 peer first")
		}
	}

	var st *storage.Store
	if liveStore != nil {
		st = liveStore
	} else {
		opened, err := storage.OpenNetwork(chainDBPath, netID)
		if err != nil {
			return "", err
		}
		defer opened.Close()
		st = opened
	}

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

	var selected []types.Tx
	var totalFees uint64
	if pool != nil {
		selected, totalFees = st.FilterBlockTxs(pool.SelectForBlock(weight.MinBlockWeight))
	}

	minerPub := w.PrimaryAddress()
	subsidy := economics.BlockSubsidy(netID, nextH)
	cbValue, ov := bits.Add64(subsidy, totalFees, 0)
	if ov != 0 {
		cbValue = subsidy
		selected = nil
	}
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], nextH)
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   []types.TxOutput{{Value: cbValue, RecipientPubKey: minerPub[:]}},
	}

	txs := append([]types.Tx{cb}, selected...)
	txids := make([]types.Hash, len(txs))
	for i := range txs {
		txids[i] = txs[i].TxID()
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

	if curH, curHash := st.Tip(); curH != tipH || curHash != tipHash {
		return "", errors.New("mobile: chain tip advanced during mining; retry on latest block")
	}
	if err := st.ApplyBlock(&blk, subsidy); err != nil {
		return "", err
	}
	if pool != nil {
		pool.RemoveConfirmed(selected)
	}
	if apiSrv != nil {
		apiSrv.PublishBlock(&blk)
	}
	if broadcaster != nil {
		broadcaster.BroadcastBlock(&blk)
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

type bgMinerHandle struct {
	cancel        context.CancelFunc
	done          chan struct{}
	threads       int
	paused        bool
	blocksMined   uint64
	lastHeight    uint64
	lastHash      string
	lastElapsedMs int64
	balance       uint64
	lastError     string
}

var (
	minerMu     sync.Mutex
	activeMiner *bgMinerHandle
)

// StartBackgroundMiner launches a continuous background CPU mining loop that mines blocks
// until StopBackgroundMiner is called. On devnet/mainnet, mining requires an active embedded
// P2P node with >= 1 connected peer and automatically pauses if peers disconnect.
func StartBackgroundMiner(backupJSON []byte, passphrase, chainDBPath string, threads int64) (string, error) {
	minerMu.Lock()
	if activeMiner != nil {
		st := minerStatusLocked()
		minerMu.Unlock()
		return st, nil
	}
	minerMu.Unlock()

	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	if threads < 1 {
		threads = 1
	}
	if threads > 8 {
		threads = 8
	}

	netID := w.Summary().NetworkID
	if netID != types.NetworkRegtest {
		nodeMu.Lock()
		n := activeNode
		nodeMu.Unlock()
		if n == nil || n.p2p == nil || n.netID != netID {
			return "", errors.New("mobile: start embedded Full Node on this network before mining")
		}
		if n.p2p.Metrics().PeersCount == 0 {
			return "", errors.New("mobile: cannot mine offline — connect embedded node to at least 1 peer first")
		}
	}

	powFn := pow.HashSHA256d
	if netID == types.NetworkTestnet {
		powFn = pow.HashArgon2id
	}
	minerPub := w.PrimaryAddress()

	ctx, cancel := context.WithCancel(context.Background())
	h := &bgMinerHandle{
		cancel:  cancel,
		done:    make(chan struct{}),
		threads: int(threads),
		balance: w.Summary().Balance,
	}

	minerMu.Lock()
	if activeMiner != nil {
		cancel()
		st := minerStatusLocked()
		minerMu.Unlock()
		return st, nil
	}
	activeMiner = h
	minerMu.Unlock()

	go func() {
		defer close(h.done)
		var ownStore *storage.Store
		defer func() {
			if ownStore != nil {
				_ = ownStore.Close()
			}
		}()

		for {
			if ctx.Err() != nil {
				return
			}

			// Prefer the embedded node's store + mempool + P2P broadcaster if running.
			nodeMu.Lock()
			var st *storage.Store
			var pool *mempool.Pool
			var broadcaster *p2p.Node
			var apiSrv *api.Server
			if activeNode != nil && activeNode.store != nil && activeNode.netID == netID {
				st = activeNode.store
				pool = activeNode.pool
				broadcaster = activeNode.p2p
				apiSrv = activeNode.apiSrv
			}
			nodeMu.Unlock()

			if netID != types.NetworkRegtest {
				if st == nil || broadcaster == nil {
					minerMu.Lock()
					h.paused = true
					h.lastError = "paused: embedded node is not running"
					minerMu.Unlock()
					select {
					case <-ctx.Done():
						return
					case <-time.After(2 * time.Second):
						continue
					}
				}
				if broadcaster.Metrics().PeersCount == 0 {
					minerMu.Lock()
					h.paused = true
					h.lastError = "paused: waiting for P2P peers"
					minerMu.Unlock()
					select {
					case <-ctx.Done():
						return
					case <-time.After(2 * time.Second):
						continue
					}
				}
				minerMu.Lock()
				h.paused = false
				minerMu.Unlock()
			}

			if st != nil && ownStore != nil {
				_ = ownStore.Close()
				ownStore = nil
			}
			if st == nil {
				if ownStore == nil {
					opened, err := storage.OpenNetwork(chainDBPath, netID)
					if err != nil {
						minerMu.Lock()
						h.lastError = err.Error()
						minerMu.Unlock()
						select {
						case <-ctx.Done():
							return
						case <-time.After(2 * time.Second):
							continue
						}
					}
					ownStore = opened
				}
				st = ownStore
			}

			tipH, tipHash := st.Tip()
			nextH := tipH + 1
			nextBits, prevTS, err := st.ExpectedNextBits()
			if err != nil {
				minerMu.Lock()
				h.lastError = err.Error()
				minerMu.Unlock()
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
					continue
				}
			}
			ts := uint64(time.Now().Unix())
			if ts < prevTS {
				ts = prevTS
			}
			subsidy := economics.BlockSubsidy(netID, nextH)
			var selected []types.Tx
			var totalFees uint64
			if pool != nil {
				selected, totalFees = st.FilterBlockTxs(pool.SelectForBlock(weight.MinBlockWeight))
			}
			cbValue, ov := bits.Add64(subsidy, totalFees, 0)
			if ov != 0 {
				cbValue = subsidy
				selected = nil
			}
			var hbuf [8]byte
			binary.LittleEndian.PutUint64(hbuf[:], nextH)
			cb := types.Tx{
				Version:   types.CurrentSchemaVersion,
				NetworkID: netID,
				Type:      types.TxTypeCoinbase,
				Inputs:    []types.TxInput{{Signature: hbuf[:]}},
				Outputs:   []types.TxOutput{{Value: cbValue, RecipientPubKey: minerPub[:]}},
			}
			txs := append([]types.Tx{cb}, selected...)
			txids := make([]types.Hash, len(txs))
			for i := range txs {
				txids[i] = txs[i].TxID()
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
				Transactions: txs,
			}

			start := time.Now()
			if err := pow.SolveContext(ctx, &blk.Header, powFn, pow.WorkerConfig{
				Threads:       h.threads,
				ThrottlePause: 2 * time.Millisecond,
			}); err != nil {
				if ctx.Err() != nil {
					return
				}
				minerMu.Lock()
				h.lastError = err.Error()
				minerMu.Unlock()
				continue
			}
			elapsedMs := time.Since(start).Milliseconds()

			// Discard stale work if the network advanced while we were hashing.
			if curH, curHash := st.Tip(); curH != tipH || curHash != tipHash {
				continue
			}
			if netID != types.NetworkRegtest && (broadcaster == nil || broadcaster.Metrics().PeersCount == 0) {
				continue
			}

			if err := st.ApplyBlock(&blk, subsidy); err != nil {
				minerMu.Lock()
				h.lastError = err.Error()
				minerMu.Unlock()
				continue
			}
			if pool != nil {
				pool.RemoveConfirmed(selected)
			}
			if apiSrv != nil {
				apiSrv.PublishBlock(&blk)
			}
			if broadcaster != nil {
				broadcaster.BroadcastBlock(&blk)
			}
			_ = w.Sync(st, nil)
			blkHash := blk.Header.Hash()

			minerMu.Lock()
			h.blocksMined++
			h.lastHeight = blk.Header.Height
			h.lastHash = hex.EncodeToString(blkHash[:])
			h.lastElapsedMs = elapsedMs
			h.balance = w.Summary().Balance
			h.lastError = ""
			minerMu.Unlock()
		}
	}()

	minerMu.Lock()
	defer minerMu.Unlock()
	return minerStatusLocked(), nil
}

// StopBackgroundMiner stops the continuous background CPU miner if running.
func StopBackgroundMiner() error {
	minerMu.Lock()
	h := activeMiner
	activeMiner = nil
	minerMu.Unlock()
	if h == nil {
		return nil
	}
	h.cancel()
	<-h.done
	return nil
}

// MinerStatusJSON returns the live status of the background CPU miner.
func MinerStatusJSON() (string, error) {
	minerMu.Lock()
	defer minerMu.Unlock()
	return minerStatusLocked(), nil
}

func minerStatusLocked() string {
	if activeMiner == nil {
		b, _ := json.Marshal(map[string]any{"running": false})
		return string(b)
	}
	b, _ := json.Marshal(map[string]any{
		"running":         true,
		"paused":          activeMiner.paused,
		"threads":         activeMiner.threads,
		"blocks_mined":    activeMiner.blocksMined,
		"last_height":     activeMiner.lastHeight,
		"last_hash":       activeMiner.lastHash,
		"last_elapsed_ms": activeMiner.lastElapsedMs,
		"balance":         activeMiner.balance,
		"last_error":      activeMiner.lastError,
	})
	return string(b)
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

// ResolveBootstrapFromRPC queries GetNetworkInfo on rpcURL and returns a comma-separated
// list of non-loopback P2P multiaddrs advertised by that node (preferring the RPC host IP),
// so a mobile embedded node automatically peers with the configured Core API node.
func ResolveBootstrapFromRPC(rpcURL, rpcToken string) (string, error) {
	rpcURL = strings.TrimSpace(rpcURL)
	if rpcURL == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	info, err := rosaria.NewClient(rpcURL, rpcToken).GetNetworkInfo(ctx)
	if err != nil {
		return "", err
	}
	rpcHost := ""
	if u, err := url.Parse(rpcURL); err == nil {
		rpcHost = u.Hostname()
	}
	var preferred, others []string
	for _, a := range info.P2PAddrs {
		if strings.Contains(a, "/ip4/127.") || strings.Contains(a, "/ip6/::1/") {
			continue
		}
		if rpcHost != "" && strings.Contains(a, "/ip4/"+rpcHost+"/") {
			preferred = append(preferred, a)
		} else {
			others = append(others, a)
		}
	}
	all := append(preferred, others...)
	return strings.Join(all, ","), nil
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
	if fee > math.MaxInt64 {
		return 0, errors.New("mobile: estimated fee exceeds int64 range")
	}
	return int64(fee), nil
}

// DiscoverNodesJSON passively listens for RosariaConnect node beacons on LAN (and future
// discovery providers) for timeoutMs milliseconds without running a local node.
func DiscoverNodesJSON(networkID, timeoutMs int64) (string, error) {
	if timeoutMs <= 0 {
		timeoutMs = 2500
	}
	if timeoutMs > 10000 {
		timeoutMs = 10000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	nodes := discovery.DiscoverAll(ctx, uint32(networkID), discovery.LANProvider{})
	b, err := json.Marshal(nodes)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// SyncRemoteSummaryJSON fetches live UTXOs for the wallet's primary address from a remote
// Core API node without needing a local chain database or embedded full node.
func SyncRemoteSummaryJSON(backupJSON []byte, passphrase, rpcURL, rpcToken string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	if err := hydrateWalletFromRemote(w, rpcURL, rpcToken); err != nil {
		return "", err
	}
	b, err := json.Marshal(w.Summary())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CreateRemoteTransferHex builds and signs a TRANSFER transaction using UTXOs fetched
// from a remote Core API node (no local full node or chain DB required).
// When fee == 0, the exact weight-based network fee is calculated automatically from the node rate.
func CreateRemoteTransferHex(backupJSON []byte, passphrase, toPubHex string, amount, fee int64, rpcURL, rpcToken string) (string, error) {
	if amount <= 0 || fee < 0 {
		return "", errors.New("mobile: invalid amount or fee")
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	if err := hydrateWalletFromRemote(w, rpcURL, rpcToken); err != nil {
		return "", err
	}
	toPub, err := crypto.ParsePubKeyHex(toPubHex)
	if err != nil {
		return "", err
	}
	var tx types.Tx
	if fee == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rate, minRate := wallet.FetchFeeRate(ctx, rpcURL, rpcToken)
		cancel()
		tx, _, err = w.CreateTransferAuto(toPub, uint64(amount), rate, minRate)
	} else {
		tx, err = w.CreateTransfer(toPub, uint64(amount), uint64(fee))
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(tx.MarshalCanonical()), nil
}

// CreateRemoteBurnHex builds and signs a BURN transaction using UTXOs fetched from a remote Core API node.
// When fee == 0, the exact weight-based network fee is calculated automatically from the node rate.
func CreateRemoteBurnHex(backupJSON []byte, passphrase string, amount, fee int64, memo, rpcURL, rpcToken string) (string, error) {
	if amount <= 0 || fee < 0 {
		return "", errors.New("mobile: invalid amount or fee")
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	if err := hydrateWalletFromRemote(w, rpcURL, rpcToken); err != nil {
		return "", err
	}
	var tx types.Tx
	if fee == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rate, minRate := wallet.FetchFeeRate(ctx, rpcURL, rpcToken)
		cancel()
		tx, _, err = w.CreateBurnAuto(uint64(amount), memo, rate, minRate)
	} else {
		tx, err = w.CreateBurn(uint64(amount), uint64(fee), memo)
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(tx.MarshalCanonical()), nil
}

// EstimateTransferFeeJSON computes the exact FeeQuote JSON (min_fee, fee, weight, inputs)
// for a TRANSFER transaction using either the remote Core API or local chain DB.
func EstimateTransferFeeJSON(backupJSON []byte, passphrase, toPubHex string, amount int64, rpcURL, rpcToken, chainDBPath string) (string, error) {
	if amount <= 0 {
		return "", errors.New("mobile: invalid amount")
	}
	toPub, err := crypto.ParsePubKeyHex(toPubHex)
	if err != nil {
		return "", err
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	rate, minRate := uint64(0), uint64(0)
	if strings.TrimSpace(rpcURL) != "" {
		if err := hydrateWalletFromRemote(w, rpcURL, rpcToken); err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rate, minRate = wallet.FetchFeeRate(ctx, rpcURL, rpcToken)
		cancel()
	} else if chainDBPath != "" {
		if err := withLocalStore(chainDBPath, w.Summary().NetworkID, func(st *storage.Store) error {
			return w.Sync(st, nil)
		}); err != nil {
			return "", err
		}
	}
	quote, err := w.EstimateTransferFee(toPub, uint64(amount), rate, minRate)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(quote)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// EstimateBurnFeeJSON computes the exact FeeQuote JSON for a BURN transaction.
func EstimateBurnFeeJSON(backupJSON []byte, passphrase string, amount int64, memo, rpcURL, rpcToken, chainDBPath string) (string, error) {
	if amount <= 0 {
		return "", errors.New("mobile: invalid amount")
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	rate, minRate := uint64(0), uint64(0)
	if strings.TrimSpace(rpcURL) != "" {
		if err := hydrateWalletFromRemote(w, rpcURL, rpcToken); err != nil {
			return "", err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rate, minRate = wallet.FetchFeeRate(ctx, rpcURL, rpcToken)
		cancel()
	} else if chainDBPath != "" {
		if err := withLocalStore(chainDBPath, w.Summary().NetworkID, func(st *storage.Store) error {
			return w.Sync(st, nil)
		}); err != nil {
			return "", err
		}
	}
	quote, err := w.EstimateBurnFee(uint64(amount), memo, rate, minRate)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(quote)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func hydrateWalletFromRemote(w *wallet.Wallet, rpcURL, rpcToken string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return w.SyncFromRPC(ctx, rpcURL, rpcToken)
}

func syncWalletMobile(w *wallet.Wallet, rpcURL, rpcToken, chainDBPath string) (uint64, uint64, error) {
	if strings.TrimSpace(rpcURL) != "" {
		if err := hydrateWalletFromRemote(w, rpcURL, rpcToken); err != nil {
			return 0, 0, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		rate, minRate := wallet.FetchFeeRate(ctx, rpcURL, rpcToken)
		cancel()
		return rate, minRate, nil
	}
	if err := withLocalStore(chainDBPath, w.Summary().NetworkID, func(st *storage.Store) error {
		return w.Sync(st, nil)
	}); err != nil {
		return 0, 0, err
	}
	return 0, 0, nil
}

// FetchAssetBalanceJSON fetches on-chain RNA asset metadata by assetIDHex along with the
// wallet's current balance for that token (from remote Core API or local chain DB).
func FetchAssetBalanceJSON(backupJSON []byte, passphrase, assetIDHex, rpcURL, rpcToken, chainDBPath string) (string, error) {
	aid, err := wallet.ParseAssetIDHex(assetIDHex)
	if err != nil {
		return "", err
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	if _, _, err := syncWalletMobile(w, rpcURL, rpcToken, chainDBPath); err != nil {
		return "", err
	}
	bal := w.AssetBalance(aid)

	var name, symbol, creatorPub, issuerPub string
	var decimals uint32
	var supply, maxSupply, createdHeight uint64
	var authActive bool

	if strings.TrimSpace(rpcURL) != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		info, err := rosaria.NewClient(rpcURL, rpcToken).GetAsset(ctx, hex.EncodeToString(aid[:]))
		cancel()
		if err != nil {
			return "", err
		}
		name, symbol, decimals = info.Name, info.Symbol, info.Decimals
		supply, maxSupply, authActive = info.Supply, info.MaxSupply, info.AuthActive
		creatorPub, issuerPub, createdHeight = info.CreatorPubKey, info.IssuerPubKey, info.CreatedHeight
	} else {
		var found bool
		if err := withLocalStore(chainDBPath, w.Summary().NetworkID, func(st *storage.Store) error {
			rec, ok := st.GetAsset(aid)
			if !ok {
				return nil
			}
			found = true
			name, symbol, decimals = rec.Name, rec.Symbol, rec.Decimals
			supply, maxSupply, authActive = rec.Supply, rec.MaxSupply, rec.AuthActive
			creatorPub = hex.EncodeToString(rec.CreatorPubKey[:])
			issuerPub = hex.EncodeToString(rec.IssuerPubKey[:])
			createdHeight = rec.CreatedHeight
			return nil
		}); err != nil {
			return "", err
		}
		if !found {
			return "", errors.New("mobile: asset not found on chain")
		}
	}

	b, err := json.Marshal(map[string]any{
		"asset_id":          hex.EncodeToString(aid[:]),
		"name":              name,
		"symbol":            symbol,
		"decimals":          decimals,
		"supply":            supply,
		"max_supply":        maxSupply,
		"auth_active":       authActive,
		"creator_pub":       creatorPub,
		"issuer_pub":        issuerPub,
		"created_height":    createdHeight,
		"balance":           bal,
		"formatted_balance": wallet.FormatAssetAmount(bal, decimals),
	})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CreateAssetJSON builds and signs an ASSET_CREATE transaction (requiring 15,000 RSRIA + weight fee).
func CreateAssetJSON(
	backupJSON []byte,
	passphrase, name, symbol string,
	decimals, initialSupply, maxSupply, nonce, fee int64,
	rpcURL, rpcToken, chainDBPath string,
) (string, error) {
	if decimals < 0 || decimals > types.MaxAssetDecimals || initialSupply < 0 || maxSupply < 0 || nonce < 0 || fee < 0 {
		return "", errors.New("mobile: invalid RNA asset creation parameters")
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	rate, minRate, err := syncWalletMobile(w, rpcURL, rpcToken, chainDBPath)
	if err != nil {
		return "", err
	}
	tx, assetID, quote, err := w.CreateAsset(
		name, symbol, uint32(decimals),
		uint64(initialSupply), uint64(maxSupply), uint64(nonce),
		rate, minRate, uint64(fee),
	)
	if err != nil {
		return "", err
	}
	txid := tx.TxID()
	b, err := json.Marshal(map[string]any{
		"txid":     hex.EncodeToString(txid[:]),
		"asset_id": hex.EncodeToString(assetID[:]),
		"fee":      quote.Fee,
		"min_fee":  quote.MinFee,
		"weight":   quote.Weight,
		"tx_hex":   hex.EncodeToString(tx.MarshalCanonical()),
	})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CreateAssetTransferHex builds and signs a TRANSFER transaction for a specific RNA assetIDHex.
func CreateAssetTransferHex(
	backupJSON []byte,
	passphrase, assetIDHex, toPubHex string,
	amount, fee int64,
	rpcURL, rpcToken, chainDBPath string,
) (string, error) {
	if amount <= 0 || fee < 0 {
		return "", errors.New("mobile: invalid asset transfer amount or fee")
	}
	aid, err := wallet.ParseAssetIDHex(assetIDHex)
	if err != nil {
		return "", err
	}
	toPub, err := crypto.ParsePubKeyHex(toPubHex)
	if err != nil {
		return "", err
	}
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	rate, minRate, err := syncWalletMobile(w, rpcURL, rpcToken, chainDBPath)
	if err != nil {
		return "", err
	}
	tx, _, err := w.CreateAssetTransfer(aid, toPub, uint64(amount), rate, minRate, uint64(fee))
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(tx.MarshalCanonical()), nil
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

// ParseRosariaURIJSON parses and validates a rosaria:// service/wallet deep-link URI.
func ParseRosariaURIJSON(rawURI string) (string, error) {
	req, err := uri.Parse(rawURI)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// SignChallengeJSON signs an off-chain service auth challenge using the wallet's primary key.
func SignChallengeJSON(backupJSON []byte, passphrase, challenge string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	pubHex, sigHex, err := w.SignAuthChallenge(challenge)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(map[string]string{
		"pubkey":    pubHex,
		"signature": sigHex,
		"challenge": challenge,
	})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// PostCallbackJSON posts a signed challenge or payment receipt JSON to a rosaria:// callback URL.
func PostCallbackJSON(callbackURL, payloadJSON string) error {
	u, err := url.Parse(strings.TrimSpace(callbackURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("mobile: callback URL must be http:// or https://")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequest(http.MethodPost, u.String(), bytes.NewBufferString(payloadJSON))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mobile: callback rejected with HTTP %d", resp.StatusCode)
	}
	return nil
}

type nodeRelayHandle struct {
	cancel   context.CancelFunc
	netID    uint32
	store    *storage.Store
	pool     *mempool.Pool
	p2p      *p2p.Node
	relay    *messenger.Node
	apiSrv   *api.Server
	rpcAddr  string
	rpcToken string
}

var (
	nodeMu     sync.Mutex
	activeNode *nodeRelayHandle
)

func parsePort(addr string) int {
	addr = strings.TrimSpace(addr)
	if addr == "" || strings.HasPrefix(addr, "unix://") {
		return 0
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p <= 0 || p > 65535 {
		return 0
	}
	return p
}

func isLoopbackListen(addr string) bool {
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

// StartNodeAndRelay starts a persistent L1 P2P full node, an E2EE messenger relay,
// and an optional Core API HTTP/WS server with configurable listen addresses,
// bootstrap peers, LAN discovery, NAT port mapping, and pruning.
func StartNodeAndRelay(
	backupJSON []byte,
	passphrase, chainDBPath, listenP2P, listenRelay, listenRPC, rpcToken, bootstrapCSV string,
	enableLAN, enableNAT bool,
	pruneKeep int64,
) (string, error) {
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
	if pruneKeep < 0 {
		pruneKeep = 0
	}
	st, err := storage.OpenNetworkWithPruning(chainDBPath, netID, uint64(pruneKeep))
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
	listenRPC = strings.TrimSpace(listenRPC)
	rpcToken = strings.TrimSpace(rpcToken)
	if listenRPC != "" && !isLoopbackListen(listenRPC) && rpcToken == "" {
		var tok [16]byte
		if _, err := rand.Read(tok[:]); err != nil {
			_ = st.Close()
			return "", err
		}
		rpcToken = hex.EncodeToString(tok[:])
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
		NetworkID:        netID,
		ListenAddrs:      []string{listenP2P},
		Bootstrap:        peers,
		BlockReward:      ledger.RegtestBlockReward,
		PoWFunc:          powFn,
		EnableNAT:        enableNAT,
		EnableMDNS:       enableLAN,
		AdvertiseRPCPort: parsePort(listenRPC),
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
		EnableNAT:   enableNAT,
	})
	if err != nil {
		_ = p2pNode.Close()
		cancel()
		_ = st.Close()
		return "", err
	}

	var apiSrv *api.Server
	var boundRPC string
	if listenRPC != "" {
		apiSrv, err = api.NewServer(api.Config{
			ListenAddr: listenRPC,
			AuthToken:  rpcToken,
			NetworkID:  netID,
			AllowWrite: true,
		}, st, pool, p2pNode)
		if err != nil {
			_ = relayNode.Close()
			_ = p2pNode.Close()
			cancel()
			_ = st.Close()
			return "", err
		}
		if err := apiSrv.Start(); err != nil {
			_ = relayNode.Close()
			_ = p2pNode.Close()
			cancel()
			_ = st.Close()
			return "", err
		}
		p2pNode.SetOnBlock(apiSrv.PublishBlock)
		boundRPC = apiSrv.Addr()
	}

	activeNode = &nodeRelayHandle{
		cancel:   cancel,
		netID:    netID,
		store:    st,
		pool:     pool,
		p2p:      p2pNode,
		relay:    relayNode,
		apiSrv:   apiSrv,
		rpcAddr:  boundRPC,
		rpcToken: rpcToken,
	}
	return nodeRelayStatusLocked(), nil
}

// StopNodeAndRelay stops the active full node, Core API server, and messenger relay if running.
func StopNodeAndRelay() error {
	nodeMu.Lock()
	h := activeNode
	activeNode = nil
	nodeMu.Unlock()
	if h == nil {
		return nil
	}
	if h.apiSrv != nil {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = h.apiSrv.Close(closeCtx)
		closeCancel()
	}
	h.cancel()
	if h.relay != nil {
		_ = h.relay.Close()
	}
	if h.p2p != nil {
		_ = h.p2p.Close()
	}
	_ = StopBackgroundMiner()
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

func nodeRelayStatusLocked() string {
	if activeNode == nil {
		b, _ := json.Marshal(map[string]any{"running": false})
		return string(b)
	}
	m := activeNode.p2p.Metrics()
	b, _ := json.Marshal(map[string]any{
		"running":         true,
		"p2p_addrs":       activeNode.p2p.Addrs(),
		"relay_addrs":     activeNode.relay.Addrs(),
		"rpc_addr":        activeNode.rpcAddr,
		"rpc_token":       activeNode.rpcToken,
		"peers_count":     m.PeersCount,
		"tip_height":      m.TipHeight,
		"utxo_count":      m.UTXOCount,
		"mempool_size":    m.MempoolSize,
		"blocks_received": m.BlocksReceived,
		"txs_received":    m.TxsReceived,
	})
	return string(b)
}
