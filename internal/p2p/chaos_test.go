package p2p

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

type chaosNode struct {
	store *storage.Store
	pool  *mempool.Pool
	node  *Node
	db    string
}

func newChaosNode(t *testing.T, ctx context.Context, dir, name string, gen types.Block) *chaosNode {
	t.Helper()
	dbPath := filepath.Join(dir, name+".db")
	st, err := storage.Open(dbPath, types.NetworkRegtest, gen, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("open store %s: %v", name, err)
	}
	pool := mempool.New(mempool.DefaultConfig())
	n, err := NewNode(ctx, Config{
		NetworkID:   types.NetworkRegtest,
		ListenAddrs: []string{"/ip4/127.0.0.1/tcp/0"},
		BlockReward: ledger.RegtestBlockReward,
		PoWFunc:     pow.HashSHA256d,
	}, st, pool)
	if err != nil {
		_ = st.Close()
		t.Fatalf("new node %s: %v", name, err)
	}
	return &chaosNode{store: st, pool: pool, node: n, db: dbPath}
}

func (c *chaosNode) close() {
	if c.node != nil {
		_ = c.node.Close()
	}
	if c.store != nil {
		_ = c.store.Close()
	}
}

func mineAndBroadcast(t *testing.T, cn *chaosNode, pub [crypto.PubKeySize]byte, count int) {
	t.Helper()
	for i := 0; i < count; i++ {
		blk := mineNextBlock(cn.store, pub, nil)
		if err := cn.store.ApplyBlock(&blk, ledger.RegtestBlockReward); err != nil {
			t.Fatalf("apply block height=%d: %v", blk.Header.Height, err)
		}
		cn.node.BroadcastBlock(&blk)
	}
}

func waitConvergence(t *testing.T, wantHeight uint64, timeout time.Duration, nodes ...*chaosNode) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		allOK := true
		var refHash types.Hash
		var refState types.Hash
		for i, cn := range nodes {
			h, bh := cn.store.Tip()
			if h != wantHeight {
				allOK = false
				break
			}
			sh := cn.store.StateHash()
			if i == 0 {
				refHash = bh
				refState = sh
			} else if bh != refHash || sh != refState {
				allOK = false
				break
			}
		}
		if allOK {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	for i, cn := range nodes {
		h, bh := cn.store.Tip()
		sh := cn.store.StateHash()
		t.Logf("node[%d]: height=%d hash=%x state=%x", i, h, bh[:8], sh[:8])
	}
	t.Fatalf("nodes did not converge to height %d within %v", wantHeight, timeout)
}

func TestChaosPartitionAndLongForkReorg(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_, pubA, _ := crypto.GenerateKey()
	_, pubB, _ := crypto.GenerateKey()
	gen, _ := makeGenesis(pubA)

	dir := t.TempDir()
	n0 := newChaosNode(t, ctx, dir, "n0", gen)
	defer n0.close()
	n1 := newChaosNode(t, ctx, dir, "n1", gen)
	defer n1.close()
	n2 := newChaosNode(t, ctx, dir, "n2", gen)
	defer n2.close()
	n3 := newChaosNode(t, ctx, dir, "n3", gen)
	defer n3.close()

	// Create two partitioned islands: [n0, n1] and [n2, n3].
	if err := n1.node.ConnectAddr(ctx, n0.node.Addrs()[0]); err != nil {
		t.Fatalf("connect n1->n0: %v", err)
	}
	if err := n3.node.ConnectAddr(ctx, n2.node.Addrs()[0]); err != nil {
		t.Fatalf("connect n3->n2: %v", err)
	}

	// Island A mines 3 blocks.
	mineAndBroadcast(t, n0, pubA, 3)
	waitConvergence(t, 3, 5*time.Second, n0, n1)

	// Island B mines a longer 6-block fork.
	mineAndBroadcast(t, n2, pubB, 6)
	waitConvergence(t, 6, 5*time.Second, n2, n3)

	// Heal partition and verify full 4-node convergence onto the heavier 6-block fork.
	if err := n0.node.ConnectAddr(ctx, n2.node.Addrs()[0]); err != nil {
		t.Fatalf("heal n0->n2: %v", err)
	}
	if err := n1.node.ConnectAddr(ctx, n3.node.Addrs()[0]); err != nil {
		t.Fatalf("heal n1->n3: %v", err)
	}
	waitConvergence(t, 6, 10*time.Second, n0, n1, n2, n3)
}

func TestChaosSpamMempoolAndP2P(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_, pub, _ := crypto.GenerateKey()
	gen, _ := makeGenesis(pub)

	dir := t.TempDir()
	victim := newChaosNode(t, ctx, dir, "victim", gen)
	defer victim.close()
	spammer := newChaosNode(t, ctx, dir, "spammer", gen)
	defer spammer.close()
	honest := newChaosNode(t, ctx, dir, "honest", gen)
	defer honest.close()

	if err := spammer.node.ConnectAddr(ctx, victim.node.Addrs()[0]); err != nil {
		t.Fatalf("connect spammer->victim: %v", err)
	}

	// Send repeated malformed blocks/txs directly over the P2P protocol until banned.
	for i := 0; i < 12; i++ {
		s, err := spammer.node.host.NewStream(ctx, victim.node.host.ID(), victim.node.proto)
		if err != nil {
			break // already banned and disconnected
		}
		_ = writeFrame(s, msgNewBlock, []byte{0xde, 0xad, 0xbe, 0xef, byte(i)})
		_ = writeFrame(s, msgNewTx, []byte{0xba, 0xad, 0xf0, 0x0d, byte(i)})
		_ = s.Close()
	}

	deadline := time.Now().Add(3 * time.Second)
	for victim.node.Metrics().BannedPeers == 0 && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if victim.node.Metrics().BannedPeers == 0 {
		t.Fatalf("expected victim to ban spamming peer, got BannedPeers=0")
	}

	// Honest peer can still connect and propagate valid blocks after spam attack.
	if err := honest.node.ConnectAddr(ctx, victim.node.Addrs()[0]); err != nil {
		t.Fatalf("connect honest->victim: %v", err)
	}
	mineAndBroadcast(t, honest, pub, 1)
	waitConvergence(t, 1, 5*time.Second, victim, honest)
}

func TestChaosNodeCrashAndRecovery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	_, pub, _ := crypto.GenerateKey()
	gen, _ := makeGenesis(pub)

	dir := t.TempDir()
	n0 := newChaosNode(t, ctx, dir, "n0", gen)
	defer n0.close()
	n1 := newChaosNode(t, ctx, dir, "n1", gen)
	defer n1.close()
	n2 := newChaosNode(t, ctx, dir, "n2", gen)

	if err := n1.node.ConnectAddr(ctx, n0.node.Addrs()[0]); err != nil {
		t.Fatalf("connect n1->n0: %v", err)
	}
	if err := n2.node.ConnectAddr(ctx, n1.node.Addrs()[0]); err != nil {
		t.Fatalf("connect n2->n1: %v", err)
	}

	mineAndBroadcast(t, n0, pub, 2)
	waitConvergence(t, 2, 5*time.Second, n0, n1, n2)

	// Crash n2 while the rest of the network continues advancing to height 5.
	n2DB := n2.db
	n2.close()

	mineAndBroadcast(t, n0, pub, 3)
	waitConvergence(t, 5, 5*time.Second, n0, n1)

	// Restart n2 from its persisted SQLite database and reconnect to n0.
	st2, err := storage.Open(n2DB, types.NetworkRegtest, gen, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("reopen n2 store: %v", err)
	}
	pool2 := mempool.New(mempool.DefaultConfig())
	node2, err := NewNode(ctx, Config{
		NetworkID:   types.NetworkRegtest,
		ListenAddrs: []string{"/ip4/127.0.0.1/tcp/0"},
		BlockReward: ledger.RegtestBlockReward,
		PoWFunc:     pow.HashSHA256d,
	}, st2, pool2)
	if err != nil {
		_ = st2.Close()
		t.Fatalf("restart n2 node: %v", err)
	}
	recovered := &chaosNode{store: st2, pool: pool2, node: node2, db: n2DB}
	defer recovered.close()

	if err := recovered.node.ConnectAddr(ctx, n0.node.Addrs()[0]); err != nil {
		t.Fatalf("reconnect recovered n2->n0: %v", err)
	}
	waitConvergence(t, 5, 8*time.Second, n0, n1, recovered)
}
