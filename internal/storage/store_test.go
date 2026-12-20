package storage

import (
	"database/sql"
	"encoding/binary"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/daa"
	"github.com/vavassxx/rosariaconnect/internal/economics"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

func makeCoinbaseTx(netID uint32, height uint64, pub [crypto.PubKeySize]byte, value uint64) types.Tx {
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], height)
	return types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   []types.TxOutput{{Value: value, RecipientPubKey: pub[:]}},
	}
}

func makeTestBlock(netID uint32, height uint64, prev types.Hash, txs []types.Tx) types.Block {
	txids := make([]types.Hash, len(txs))
	for i := range txs {
		txids[i] = txs[i].TxID()
	}
	b := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    netID,
			Height:       height,
			PreviousHash: prev,
			MerkleRoot:   types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, txids),
			Timestamp:    1765650000 + height*60,
			Bits:         pow.RegtestBits,
		},
		Transactions: txs,
	}
	pow.Solve(&b.Header)
	return b
}

func TestPersistenceAndReopen(t *testing.T) {
	priv, pub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	_, bobPub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey bob: %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "chain.db")
	cb0 := makeCoinbaseTx(types.NetworkRegtest, 0, pub, ledger.RegtestBlockReward)
	genesis := makeTestBlock(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})

	s, err := Open(dbPath, types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// Verify WAL mode is active.
	var journalMode string
	if err := s.db.QueryRow(`PRAGMA journal_mode;`).Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected wal mode, got %q", journalMode)
	}

	// Block 1: spend genesis coinbase.
	utxo0 := types.OutPoint{TxID: cb0.TxID(), Vout: 0}
	tx1 := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: utxo0, PubKey: pub[:]}},
		Outputs: []types.TxOutput{
			{Value: 10 * types.Coin, RecipientPubKey: bobPub[:]},
			{Value: 39 * types.Coin, RecipientPubKey: pub[:]},
		},
	}
	sh, err := tx1.SigHash(0)
	if err != nil {
		t.Fatalf("SigHash: %v", err)
	}
	sig, err := crypto.Sign(priv, sh)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	tx1.Inputs[0].Signature = sig[:]

	cb1 := makeCoinbaseTx(types.NetworkRegtest, 1, pub, ledger.RegtestBlockReward+1*types.Coin)
	b1 := makeTestBlock(types.NetworkRegtest, 1, genesis.Header.Hash(), []types.Tx{cb1, tx1})
	if err := s.ApplyBlock(&b1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock b1: %v", err)
	}

	wantHeight, wantHash := s.Tip()
	wantState := s.StateHash()
	wantCount := s.UTXOCount()
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Reopen and verify full state restoration.
	s2, err := Open(dbPath, types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer s2.Close()

	gotH, gotHash := s2.Tip()
	if gotH != wantHeight || gotHash != wantHash {
		t.Fatalf("tip mismatch: got (%d, %x), want (%d, %x)", gotH, gotHash, wantHeight, wantHash)
	}
	if s2.StateHash() != wantState {
		t.Fatalf("state hash mismatch after reopen")
	}
	if s2.UTXOCount() != wantCount {
		t.Fatalf("utxo count mismatch: got %d, want %d", s2.UTXOCount(), wantCount)
	}
	loadedB1, err := s2.GetBlockByHeight(1)
	if err != nil || loadedB1.Header.Hash() != b1.Header.Hash() {
		t.Fatalf("GetBlockByHeight(1) failed: %v", err)
	}
	loadedByHash, err := s2.GetBlockByHash(b1.Header.Hash())
	if err != nil || loadedByHash.Header.Height != 1 {
		t.Fatalf("GetBlockByHash failed: %v", err)
	}
}

func TestNetworkGenesisAndSchemaGuards(t *testing.T) {
	_, pub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dbPath := filepath.Join(t.TempDir(), "guard.db")
	cb0 := makeCoinbaseTx(types.NetworkRegtest, 0, pub, ledger.RegtestBlockReward)
	genesis := makeTestBlock(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})

	s, err := Open(dbPath, types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	_ = s.Close()

	// Wrong network_id.
	otherNetGen := makeTestBlock(types.NetworkMainnet, 0, types.Hash{}, []types.Tx{
		makeCoinbaseTx(types.NetworkMainnet, 0, pub, ledger.RegtestBlockReward),
	})
	if _, err := Open(dbPath, types.NetworkMainnet, otherNetGen, ledger.RegtestBlockReward); !errors.Is(err, ErrNetworkMismatch) {
		t.Fatalf("expected ErrNetworkMismatch, got %v", err)
	}

	// Wrong genesis block.
	otherGen := makeTestBlock(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{
		makeCoinbaseTx(types.NetworkRegtest, 0, pub, 10*types.Coin),
	})
	if _, err := Open(dbPath, types.NetworkRegtest, otherGen, ledger.RegtestBlockReward); !errors.Is(err, ErrGenesisMismatch) {
		t.Fatalf("expected ErrGenesisMismatch, got %v", err)
	}

	// Future schema version guard.
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	if _, err := rawDB.Exec(`PRAGMA user_version = 999;`); err != nil {
		t.Fatalf("set user_version: %v", err)
	}
	_ = rawDB.Close()

	if _, err := Open(dbPath, types.NetworkRegtest, genesis, ledger.RegtestBlockReward); !errors.Is(err, ErrUnsupportedSchema) {
		t.Fatalf("expected ErrUnsupportedSchema, got %v", err)
	}
}

func TestCrashRecoveryAndAtomicity(t *testing.T) {
	_, pub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	dbPath := filepath.Join(t.TempDir(), "crash.db")
	cb0 := makeCoinbaseTx(types.NetworkRegtest, 0, pub, ledger.RegtestBlockReward)
	genesis := makeTestBlock(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})

	s, err := Open(dbPath, types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	wantState := s.StateHash()

	// Invalid block (excessive coinbase) must leave both memory and SQLite unchanged.
	badCB := makeCoinbaseTx(types.NetworkRegtest, 1, pub, ledger.RegtestBlockReward+1)
	badBlock := makeTestBlock(types.NetworkRegtest, 1, genesis.Header.Hash(), []types.Tx{badCB})
	if err := s.ApplyBlock(&badBlock, ledger.RegtestBlockReward); err == nil {
		t.Fatalf("expected ApplyBlock error for excessive coinbase")
	}
	if h, _ := s.Tip(); h != 0 || s.StateHash() != wantState {
		t.Fatalf("store state modified after failed ApplyBlock")
	}

	// Simulate an uncommitted write transaction aborted before commit.
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if _, err := tx.Exec(`DELETE FROM utxos`); err != nil {
		t.Fatalf("DELETE: %v", err)
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES ('tip_height', ?)`, encodeUint64(99)); err != nil {
		t.Fatalf("UPDATE meta: %v", err)
	}
	// Simulate crash by rolling back / closing without commit.
	_ = tx.Rollback()
	_ = s.Close()

	s2, err := Open(dbPath, types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("Reopen after aborted tx: %v", err)
	}
	defer s2.Close()
	if h, _ := s2.Tip(); h != 0 {
		t.Fatalf("expected tip height 0 after rollback, got %d", h)
	}
	if s2.StateHash() != wantState {
		t.Fatalf("state hash mismatch after crash recovery")
	}
}

func TestChainworkAndReorg(t *testing.T) {
	alicePriv, alicePub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey alice: %v", err)
	}
	_, bobPub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey bob: %v", err)
	}

	dbPath := filepath.Join(t.TempDir(), "reorg.db")
	cb0 := makeCoinbaseTx(types.NetworkRegtest, 0, alicePub, ledger.RegtestBlockReward)
	genesis := makeTestBlock(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})

	s, err := Open(dbPath, types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer s.Close()

	genUTXO := types.OutPoint{TxID: cb0.TxID(), Vout: 0}

	// Branch A: Block A1 sends 10 RSRIA to Bob.
	txA1 := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: genUTXO, PubKey: alicePub[:]}},
		Outputs: []types.TxOutput{
			{Value: 10 * types.Coin, RecipientPubKey: bobPub[:]},
			{Value: 39 * types.Coin, RecipientPubKey: alicePub[:]},
		},
	}
	shA1, _ := txA1.SigHash(0)
	sigA1, _ := crypto.Sign(alicePriv, shA1)
	txA1.Inputs[0].Signature = sigA1[:]

	cbA1 := makeCoinbaseTx(types.NetworkRegtest, 1, alicePub, ledger.RegtestBlockReward+1*types.Coin)
	blkA1 := makeTestBlock(types.NetworkRegtest, 1, genesis.Header.Hash(), []types.Tx{cbA1, txA1})
	if err := s.ApplyBlock(&blkA1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock A1: %v", err)
	}
	bobUTXO := types.OutPoint{TxID: txA1.TxID(), Vout: 0}
	if _, ok := s.GetUTXO(bobUTXO); !ok {
		t.Fatalf("expected Bob UTXO on branch A")
	}

	// Branch B: Block B1 from genesis (same work -> stays on A1).
	txB1 := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: genUTXO, PubKey: alicePub[:]}},
		Outputs:   []types.TxOutput{{Value: 49 * types.Coin, RecipientPubKey: alicePub[:]}},
	}
	shB1, _ := txB1.SigHash(0)
	sigB1, _ := crypto.Sign(alicePriv, shB1)
	txB1.Inputs[0].Signature = sigB1[:]

	cbB1 := makeCoinbaseTx(types.NetworkRegtest, 1, bobPub, ledger.RegtestBlockReward+1*types.Coin)
	blkB1 := makeTestBlock(types.NetworkRegtest, 1, genesis.Header.Hash(), []types.Tx{cbB1, txB1})
	if err := s.ApplyBlock(&blkB1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock B1: %v", err)
	}
	if h, hash := s.Tip(); h != 1 || hash != blkA1.Header.Hash() {
		t.Fatalf("expected equal-work fork to keep A1, got (%d, %x)", h, hash)
	}

	// Branch B extends with B2 -> heavier chainwork triggers reorg to B2.
	cbB2 := makeCoinbaseTx(types.NetworkRegtest, 2, bobPub, ledger.RegtestBlockReward)
	blkB2 := makeTestBlock(types.NetworkRegtest, 2, blkB1.Header.Hash(), []types.Tx{cbB2})
	if err := s.ApplyBlock(&blkB2, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock B2 (reorg): %v", err)
	}

	if h, hash := s.Tip(); h != 2 || hash != blkB2.Header.Hash() {
		t.Fatalf("expected tip (2, B2), got (%d, %x)", h, hash)
	}
	if _, ok := s.GetUTXO(bobUTXO); ok {
		t.Fatalf("expected Bob UTXO from disconnected branch A1 to be removed")
	}
	b1Out := types.OutPoint{TxID: txB1.TxID(), Vout: 0}
	if _, ok := s.GetUTXO(b1Out); !ok {
		t.Fatalf("expected txB1 UTXO from connected branch B to be present")
	}

	// Reopen DB and verify tip, tipWork, and stateHash persist after reorg.
	wantWork := s.TipWork()
	wantState := s.StateHash()
	_ = s.Close()

	s2, err := Open(dbPath, types.NetworkRegtest, genesis, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("Reopen after reorg: %v", err)
	}
	defer s2.Close()
	if s2.TipWork().Cmp(wantWork) != 0 || s2.StateHash() != wantState {
		t.Fatalf("reorged state mismatch after reopen")
	}
}

func TestStoreEnforcesPoWAndDAA(t *testing.T) {
	_, pub, _ := crypto.GenerateKey()
	p := daa.Params{
		TargetBlockTime:     60,
		Window:              5,
		MaxAdjustmentFactor: 4,
		PowLimitBits:        pow.RegtestBits,
	}

	cb0 := makeCoinbaseTx(types.NetworkRegtest, 0, pub, ledger.RegtestBlockReward)
	genesis := makeTestBlock(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})

	st, err := OpenWithOptions(filepath.Join(t.TempDir(), "daa.db"), types.NetworkRegtest, genesis, ledger.RegtestBlockReward, Options{
		PoWFunc:   pow.HashSHA256d,
		DAAParams: &p,
	})
	if err != nil {
		t.Fatalf("OpenWithOptions: %v", err)
	}
	defer st.Close()

	// Invalid PoW (impossible target) must be rejected by Store.ApplyBlock.
	badPoW := makeTestBlock(types.NetworkRegtest, 1, genesis.Header.Hash(), []types.Tx{
		makeCoinbaseTx(types.NetworkRegtest, 1, pub, ledger.RegtestBlockReward),
	})
	badPoW.Header.Bits = 0x01000001
	if err := st.ApplyBlock(&badPoW, ledger.RegtestBlockReward); !errors.Is(err, pow.ErrInvalidPoW) {
		t.Fatalf("expected ErrInvalidPoW, got %v", err)
	}

	// Build 4 fast blocks (15s each) up to height 4.
	prevHash := genesis.Header.Hash()
	prevTS := genesis.Header.Timestamp
	for h := uint64(1); h < p.Window; h++ {
		cb := makeCoinbaseTx(types.NetworkRegtest, h, pub, ledger.RegtestBlockReward)
		b := types.Block{
			Header: types.BlockHeader{
				Version:      types.CurrentSchemaVersion,
				NetworkID:    types.NetworkRegtest,
				Height:       h,
				PreviousHash: prevHash,
				MerkleRoot:   types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, []types.Hash{cb.TxID()}),
				Timestamp:    prevTS + 15,
				Bits:         pow.RegtestBits,
			},
			Transactions: []types.Tx{cb},
		}
		pow.Solve(&b.Header)
		if err := st.ApplyBlock(&b, ledger.RegtestBlockReward); err != nil {
			t.Fatalf("ApplyBlock h=%d: %v", h, err)
		}
		prevHash = b.Header.Hash()
		prevTS = b.Header.Timestamp
	}

	// At height 5 (window boundary), keeping old bits must fail with ErrInvalidDifficulty.
	cb5 := makeCoinbaseTx(types.NetworkRegtest, 5, pub, ledger.RegtestBlockReward)
	wrongBits := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    types.NetworkRegtest,
			Height:       5,
			PreviousHash: prevHash,
			MerkleRoot:   types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, []types.Hash{cb5.TxID()}),
			Timestamp:    prevTS + 15,
			Bits:         pow.RegtestBits,
		},
		Transactions: []types.Tx{cb5},
	}
	pow.Solve(&wrongBits.Header)
	if err := st.ApplyBlock(&wrongBits, ledger.RegtestBlockReward); !errors.Is(err, ErrInvalidDifficulty) {
		t.Fatalf("expected ErrInvalidDifficulty at window boundary, got %v", err)
	}
}

func TestPruneOldBlocksPreservesUTXOAndStateHash(t *testing.T) {
	_, pub, _ := crypto.GenerateKey()
	cb0 := makeCoinbaseTx(types.NetworkRegtest, 0, pub, ledger.RegtestBlockReward)
	genesis := makeTestBlock(types.NetworkRegtest, 0, types.Hash{}, []types.Tx{cb0})

	dbPath := filepath.Join(t.TempDir(), "pruned.db")
	st, err := OpenWithOptions(dbPath, types.NetworkRegtest, genesis, ledger.RegtestBlockReward, Options{
		PoWFunc:          pow.HashSHA256d,
		KeepRecentBlocks: 2,
	})
	if err != nil {
		t.Fatalf("OpenWithOptions: %v", err)
	}
	defer st.Close()

	prev := genesis.Header.Hash()
	for h := uint64(1); h <= 5; h++ {
		cb := makeCoinbaseTx(types.NetworkRegtest, h, pub, ledger.RegtestBlockReward)
		b := makeTestBlock(types.NetworkRegtest, h, prev, []types.Tx{cb})
		if err := st.ApplyBlock(&b, ledger.RegtestBlockReward); err != nil {
			t.Fatalf("ApplyBlock h=%d: %v", h, err)
		}
		prev = b.Header.Hash()
	}

	wantState := st.StateHash()
	wantCount := st.UTXOCount()

	// Genesis (0) and recent blocks (4, 5) remain; blocks 1..3 are pruned.
	if _, err := st.GetBlockByHeight(0); err != nil {
		t.Fatalf("genesis should be preserved: %v", err)
	}
	if _, err := st.GetBlockByHeight(2); !errors.Is(err, ErrBlockPruned) {
		t.Fatalf("expected ErrBlockPruned for height 2, got %v", err)
	}
	if _, err := st.GetBlockByHeight(5); err != nil {
		t.Fatalf("recent block 5 should be preserved: %v", err)
	}
	if st.StateHash() != wantState || st.UTXOCount() != wantCount {
		t.Fatalf("state hash or UTXO count changed after pruning")
	}
}

func TestReorgWithDecayingSubsidyCurve(t *testing.T) {
	_, alicePub, _ := crypto.GenerateKey()
	_, bobPub, _ := crypto.GenerateKey()

	cb0 := makeCoinbaseTx(types.NetworkTestnet, 0, alicePub, economics.BlockSubsidy(types.NetworkTestnet, 0))
	genesis := makeTestBlock(types.NetworkTestnet, 0, types.Hash{}, []types.Tx{cb0})

	st, err := OpenWithOptions(filepath.Join(t.TempDir(), "reorg-subsidy.db"), types.NetworkTestnet, genesis, ledger.RegtestBlockReward, Options{
		PoWFunc: pow.HashSHA256d,
		SubsidyFn: func(h uint64) uint64 {
			return economics.BlockSubsidy(types.NetworkTestnet, h)
		},
	})
	if err != nil {
		t.Fatalf("OpenWithOptions: %v", err)
	}
	defer st.Close()

	// Branch A: 3 blocks with decaying per-height subsidy.
	prevA := genesis.Header.Hash()
	for h := uint64(1); h <= 3; h++ {
		sub := economics.BlockSubsidy(types.NetworkTestnet, h)
		cb := makeCoinbaseTx(types.NetworkTestnet, h, alicePub, sub)
		b := makeTestBlock(types.NetworkTestnet, h, prevA, []types.Tx{cb})
		if err := st.ApplyBlock(&b, ledger.RegtestBlockReward); err != nil {
			t.Fatalf("ApplyBlock A%d: %v", h, err)
		}
		prevA = b.Header.Hash()
	}

	// Branch B: 5 blocks from genesis with decaying per-height subsidy -> triggers multi-block reorg.
	prevB := genesis.Header.Hash()
	for h := uint64(1); h <= 5; h++ {
		sub := economics.BlockSubsidy(types.NetworkTestnet, h)
		cb := makeCoinbaseTx(types.NetworkTestnet, h, bobPub, sub)
		b := makeTestBlock(types.NetworkTestnet, h, prevB, []types.Tx{cb})
		if err := st.ApplyBlock(&b, ledger.RegtestBlockReward); err != nil {
			t.Fatalf("ApplyBlock B%d (reorg with decaying subsidy): %v", h, err)
		}
		prevB = b.Header.Hash()
	}
	if h, hash := st.Tip(); h != 5 || hash != prevB {
		t.Fatalf("expected reorg to branch B tip 5, got (%d, %x)", h, hash)
	}
}
