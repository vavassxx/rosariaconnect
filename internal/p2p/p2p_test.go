package p2p

import (
	"context"
	"encoding/binary"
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

func makeGenesis(pub [crypto.PubKeySize]byte) (types.Block, types.OutPoint) {
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: []byte("p2p-genesis")}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: pub[:]}},
	}
	gen := types.Block{
		Header: types.BlockHeader{
			Version:    types.CurrentSchemaVersion,
			NetworkID:  types.NetworkRegtest,
			Height:     0,
			MerkleRoot: types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, []types.Hash{cb.TxID()}),
			Timestamp:  1765650000,
			Bits:       pow.RegtestBits,
		},
		Transactions: []types.Tx{cb},
	}
	return gen, types.OutPoint{TxID: cb.TxID(), Vout: 0}
}

func mineNextBlock(st *storage.Store, minerPub [crypto.PubKeySize]byte, txs []types.Tx) types.Block {
	tipH, tipHash := st.Tip()
	nextH := tipH + 1
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], nextH)

	var totalFees uint64
	for i := range txs {
		fee, _, err := st.ValidateTx(&txs[i])
		if err == nil {
			totalFees += fee
		}
	}
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward + totalFees, RecipientPubKey: minerPub[:]}},
	}
	all := append([]types.Tx{cb}, txs...)
	txids := make([]types.Hash, len(all))
	for i := range all {
		txids[i] = all[i].TxID()
	}
	blk := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    types.NetworkRegtest,
			Height:       nextH,
			PreviousHash: tipHash,
			MerkleRoot:   types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, txids),
			Timestamp:    1765650000 + nextH*60,
			Bits:         pow.RegtestBits,
		},
		Transactions: all,
	}
	pow.Solve(&blk.Header)
	return blk
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

func TestThreeNodeSyncGossipAndRestart(t *testing.T) {
	alicePriv, alicePub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey alice: %v", err)
	}
	_, bobPub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey bob: %v", err)
	}

	gen, genUTXO := makeGenesis(alicePub)
	tmp := t.TempDir()

	stA, err := storage.Open(filepath.Join(tmp, "a.db"), types.NetworkRegtest, gen, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("open A: %v", err)
	}
	defer stA.Close()
	stB, err := storage.Open(filepath.Join(tmp, "b.db"), types.NetworkRegtest, gen, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("open B: %v", err)
	}
	defer stB.Close()
	dbCPath := filepath.Join(tmp, "c.db")
	stC, err := storage.Open(dbCPath, types.NetworkRegtest, gen, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("open C: %v", err)
	}

	ctx := t.Context()
	poolA := mempool.New(mempool.DefaultConfig())
	poolB := mempool.New(mempool.DefaultConfig())
	poolC := mempool.New(mempool.DefaultConfig())

	nodeA, err := NewNode(ctx, Config{NetworkID: types.NetworkRegtest, BlockReward: ledger.RegtestBlockReward}, stA, poolA)
	if err != nil {
		t.Fatalf("NewNode A: %v", err)
	}
	defer nodeA.Close()

	addrA := nodeA.Addrs()[0]

	nodeB, err := NewNode(ctx, Config{
		NetworkID:   types.NetworkRegtest,
		Bootstrap:   []string{addrA},
		BlockReward: ledger.RegtestBlockReward,
	}, stB, poolB)
	if err != nil {
		t.Fatalf("NewNode B: %v", err)
	}
	defer nodeB.Close()

	nodeC, err := NewNode(ctx, Config{
		NetworkID:   types.NetworkRegtest,
		Bootstrap:   []string{addrA},
		BlockReward: ledger.RegtestBlockReward,
	}, stC, poolC)
	if err != nil {
		t.Fatalf("NewNode C: %v", err)
	}

	waitUntil(t, 5*time.Second, func() bool {
		return nodeA.Metrics().PeersCount == 2
	})

	// 1. Node A submits a TRANSFER tx to mempool and gossips it to B and C.
	tx1 := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: genUTXO, PubKey: alicePub[:]}},
		Outputs: []types.TxOutput{
			{Value: 10 * types.Coin, RecipientPubKey: bobPub[:]},
			{Value: 39 * types.Coin, RecipientPubKey: alicePub[:]},
		},
	}
	sh, _ := tx1.SigHash(0)
	sig, _ := crypto.Sign(alicePriv, sh)
	tx1.Inputs[0].Signature = sig[:]

	if err := poolA.Add(&tx1, stA); err != nil {
		t.Fatalf("poolA.Add: %v", err)
	}
	nodeA.BroadcastTx(&tx1)

	waitUntil(t, 5*time.Second, func() bool {
		return poolB.Contains(tx1.TxID()) && poolC.Contains(tx1.TxID())
	})

	// 2. Node C goes offline (simulating node restart).
	_ = nodeC.Close()
	_ = stC.Close()

	// 3. Node A mines block 1 (including tx1) and block 2, broadcasting to B.
	blk1 := mineNextBlock(stA, alicePub, poolA.SelectForBlock(200_000))
	if err := stA.ApplyBlock(&blk1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock 1: %v", err)
	}
	poolA.RemoveConfirmed(blk1.Transactions)
	nodeA.BroadcastBlock(&blk1)

	blk2 := mineNextBlock(stA, alicePub, nil)
	if err := stA.ApplyBlock(&blk2, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock 2: %v", err)
	}
	nodeA.BroadcastBlock(&blk2)

	waitUntil(t, 5*time.Second, func() bool {
		hB, hashB := stB.Tip()
		_, hashA := stA.Tip()
		return hB == 2 && hashB == hashA
	})

	// 4. Node C restarts and reconnects to A; it must sync blocks 1 & 2 and match stateHash.
	stC2, err := storage.Open(dbCPath, types.NetworkRegtest, gen, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("reopen C: %v", err)
	}
	defer stC2.Close()

	nodeC2, err := NewNode(ctx, Config{
		NetworkID:   types.NetworkRegtest,
		Bootstrap:   []string{addrA},
		BlockReward: ledger.RegtestBlockReward,
	}, stC2, mempool.New(mempool.DefaultConfig()))
	if err != nil {
		t.Fatalf("restart C: %v", err)
	}
	defer nodeC2.Close()

	waitUntil(t, 5*time.Second, func() bool {
		hC, hashC := stC2.Tip()
		_, hashA := stA.Tip()
		return hC == 2 && hashC == hashA
	})

	if stA.StateHash() != stB.StateHash() || stA.StateHash() != stC2.StateHash() {
		t.Fatalf("state hash mismatch across A, B, C")
	}

	// 5. Spam/invalid PoW test: send a bad PoW block from B to A -> A must ban B.
	badBlk := mineNextBlock(stB, bobPub, nil)
	badBlk.Header.Bits = 0x01000001 // impossible target -> invalid PoW
	s, err := nodeB.host.NewStream(context.Background(), nodeA.host.ID(), nodeA.proto)
	if err != nil {
		t.Fatalf("NewStream B->A: %v", err)
	}
	_ = writeFrame(s, msgNewBlock, badBlk.MarshalCanonical())
	_ = s.Close()

	waitUntil(t, 5*time.Second, func() bool {
		return nodeA.Metrics().BannedPeers >= 1
	})
}

func TestDeepForkRewindSync(t *testing.T) {
	_, alicePub, _ := crypto.GenerateKey()
	_, bobPub, _ := crypto.GenerateKey()
	gen, _ := makeGenesis(alicePub)
	tmp := t.TempDir()

	stA, err := storage.Open(filepath.Join(tmp, "a.db"), types.NetworkRegtest, gen, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("open A: %v", err)
	}
	defer stA.Close()
	stB, err := storage.Open(filepath.Join(tmp, "b.db"), types.NetworkRegtest, gen, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("open B: %v", err)
	}
	defer stB.Close()

	// Node B mines 18 blocks on branch B; Node A mines 20 blocks on branch A (> 16 blocks fork!).
	for range 18 {
		b := mineNextBlock(stB, bobPub, nil)
		if err := stB.ApplyBlock(&b, ledger.RegtestBlockReward); err != nil {
			t.Fatalf("B apply: %v", err)
		}
	}
	for range 20 {
		b := mineNextBlock(stA, alicePub, nil)
		if err := stA.ApplyBlock(&b, ledger.RegtestBlockReward); err != nil {
			t.Fatalf("A apply: %v", err)
		}
	}

	ctx := t.Context()
	nodeA, err := NewNode(ctx, Config{NetworkID: types.NetworkRegtest, BlockReward: ledger.RegtestBlockReward}, stA, mempool.New(mempool.DefaultConfig()))
	if err != nil {
		t.Fatalf("NewNode A: %v", err)
	}
	defer nodeA.Close()

	nodeB, err := NewNode(ctx, Config{
		NetworkID:   types.NetworkRegtest,
		Bootstrap:   []string{nodeA.Addrs()[0]},
		BlockReward: ledger.RegtestBlockReward,
	}, stB, mempool.New(mempool.DefaultConfig()))
	if err != nil {
		t.Fatalf("NewNode B: %v", err)
	}
	defer nodeB.Close()

	waitUntil(t, 10*time.Second, func() bool {
		hB, hashB := stB.Tip()
		_, hashA := stA.Tip()
		return hB == 20 && hashB == hashA
	})
	if stA.StateHash() != stB.StateHash() {
		t.Fatalf("state hash mismatch after deep fork sync")
	}
}
