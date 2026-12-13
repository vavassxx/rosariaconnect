package storage

import (
	"database/sql"
	"encoding/binary"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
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
	return types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    netID,
			Height:       height,
			PreviousHash: prev,
			MerkleRoot:   types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, txids),
			Timestamp:    1765650000 + height*60,
			Bits:         0x207fffff,
		},
		Transactions: txs,
	}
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
