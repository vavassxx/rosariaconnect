// Package storage provides crash-safe SQLite persistence for RosariaConnect blocks,
// UTXO state, and chain metadata using pure-Go modernc.org/sqlite (no cgo).
package storage

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/types"
	_ "modernc.org/sqlite"
)

const currentDBSchemaVersion = 1

var (
	ErrUnsupportedSchema = errors.New("storage: unsupported database schema version")
	ErrNetworkMismatch   = errors.New("storage: database network_id mismatch")
	ErrGenesisMismatch   = errors.New("storage: database genesis hash mismatch")
	ErrInvalidChainLink  = errors.New("storage: block does not extend current tip")
	ErrNotFound          = errors.New("storage: not found")
)

// Store manages persistent chain state in SQLite with a single-writer lock.
type Store struct {
	mu        sync.Mutex
	db        *sql.DB
	networkID uint32
	tipHeight uint64
	tipHash   types.Hash
	utxo      *ledger.UTXOSet
}

// Open opens or initializes a RosariaConnect SQLite database at dbPath.
// On a fresh database, it applies schema migrations and commits genesis as block 0.
// On an existing database, it verifies networkID and genesis hash and restores the UTXO set.
func Open(dbPath string, networkID uint32, genesis types.Block, genesisReward uint64) (*Store, error) {
	if genesis.Header.Height != 0 || genesis.Header.PreviousHash != (types.Hash{}) {
		return nil, fmt.Errorf("%w: invalid genesis header", ErrGenesisMismatch)
	}
	if genesis.Header.NetworkID != networkID {
		return nil, fmt.Errorf("%w: genesis network %d != %d", ErrNetworkMismatch, genesis.Header.NetworkID, networkID)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("storage: open sqlite: %w", err)
	}
	// Single-writer constraint prevents SQLITE_BUSY across goroutines.
	db.SetMaxOpenConns(1)

	if err := configurePragmas(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	s := &Store{
		db:        db,
		networkID: networkID,
		utxo:      ledger.NewUTXOSet(),
	}
	if err := s.initOrLoad(genesis, genesisReward); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying SQLite database.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	err := s.db.Close()
	s.db = nil
	return err
}

// Tip returns the current chain height and block hash.
func (s *Store) Tip() (uint64, types.Hash) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tipHeight, s.tipHash
}

// StateHash returns the deterministic UTXO state hash of the current tip.
func (s *Store) StateHash() types.Hash {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.utxo.StateHash(s.networkID, types.CurrentSchemaVersion)
}

// UTXOCount returns the number of unspent outputs in the UTXO set.
func (s *Store) UTXOCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.utxo.Len()
}

// GetUTXO returns a UTXOEntry if it exists in the active UTXO set.
func (s *Store) GetUTXO(op types.OutPoint) (ledger.UTXOEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.utxo.Get(op)
}

// ListUTXOsForPubKey returns all unspent outputs owned by pub, sorted deterministically.
func (s *Store) ListUTXOsForPubKey(pub [crypto.PubKeySize]byte) []ledger.OwnedUTXO {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.utxo.ListForPubKey(pub)
}

// ValidateTx validates a transaction against the current UTXO state without mutating storage.
func (s *Store) ValidateTx(tx *types.Tx) (fee uint64, burned uint64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.utxo.ValidateTx(tx, s.networkID)
}

// ApplyBlock validates blk as the next block on top of the current tip and commits it atomically.
func (s *Store) ApplyBlock(blk *types.Block, blockReward uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if blk.Header.Height != s.tipHeight+1 || blk.Header.PreviousHash != s.tipHash {
		return fmt.Errorf("%w: got height=%d prev=%x, want height=%d prev=%x",
			ErrInvalidChainLink, blk.Header.Height, blk.Header.PreviousHash, s.tipHeight+1, s.tipHash)
	}

	staged := s.utxo.Clone()
	if err := staged.ApplyBlock(blk, s.networkID, blockReward); err != nil {
		return err
	}

	if err := s.commitBlock(blk, staged); err != nil {
		return err
	}
	s.utxo = staged
	s.tipHeight = blk.Header.Height
	s.tipHash = blk.Header.Hash()
	return nil
}

// GetBlockByHeight loads and canonically decodes a block at height.
func (s *Store) GetBlockByHeight(height uint64) (types.Block, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var raw []byte
	err := s.db.QueryRow(`SELECT raw FROM blocks WHERE height = ?`, encodeUint64(height)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return types.Block{}, ErrNotFound
	}
	if err != nil {
		return types.Block{}, err
	}
	var blk types.Block
	if err := blk.UnmarshalCanonical(raw); err != nil {
		return types.Block{}, err
	}
	return blk, nil
}

// GetBlockByHash loads and canonically decodes a block by its header hash.
func (s *Store) GetBlockByHash(h types.Hash) (types.Block, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var raw []byte
	err := s.db.QueryRow(`SELECT raw FROM blocks WHERE hash = ?`, h[:]).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return types.Block{}, ErrNotFound
	}
	if err != nil {
		return types.Block{}, err
	}
	var blk types.Block
	if err := blk.UnmarshalCanonical(raw); err != nil {
		return types.Block{}, err
	}
	return blk, nil
}

func configurePragmas(db *sql.DB) error {
	pragmas := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA synchronous=FULL;`,
		`PRAGMA foreign_keys=ON;`,
		`PRAGMA busy_timeout=5000;`,
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			return fmt.Errorf("storage: %s: %w", p, err)
		}
	}
	return nil
}

func migrate(db *sql.DB) error {
	var ver int
	if err := db.QueryRow(`PRAGMA user_version;`).Scan(&ver); err != nil {
		return fmt.Errorf("storage: read user_version: %w", err)
	}
	if ver > currentDBSchemaVersion {
		return fmt.Errorf("%w: db=%d supported=%d", ErrUnsupportedSchema, ver, currentDBSchemaVersion)
	}
	if ver == 0 {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		stmts := []string{
			`CREATE TABLE IF NOT EXISTS meta (
				key TEXT PRIMARY KEY,
				value BLOB NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS blocks (
				height BLOB PRIMARY KEY,
				hash BLOB NOT NULL UNIQUE,
				raw BLOB NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS utxos (
				txid BLOB NOT NULL,
				vout INTEGER NOT NULL,
				value BLOB NOT NULL,
				pubkey BLOB NOT NULL,
				height BLOB NOT NULL,
				is_coinbase INTEGER NOT NULL,
				PRIMARY KEY (txid, vout)
			);`,
			fmt.Sprintf(`PRAGMA user_version = %d;`, currentDBSchemaVersion),
		}
		for _, stmt := range stmts {
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("storage: migrate v1: %w", err)
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) initOrLoad(genesis types.Block, genesisReward uint64) error {
	genesisHash := genesis.Header.Hash()

	var netBytes []byte
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'network_id'`).Scan(&netBytes)
	if errors.Is(err, sql.ErrNoRows) {
		staged := ledger.NewUTXOSet()
		if err := staged.ApplyBlock(&genesis, s.networkID, genesisReward); err != nil {
			return fmt.Errorf("storage: invalid genesis block: %w", err)
		}
		if err := s.initGenesis(genesis, genesisHash); err != nil {
			return err
		}
		s.utxo = staged
		s.tipHeight = 0
		s.tipHash = genesisHash
		return nil
	}
	if err != nil {
		return err
	}
	if len(netBytes) != 4 || binary.LittleEndian.Uint32(netBytes) != s.networkID {
		return ErrNetworkMismatch
	}

	var storedGenesis []byte
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'genesis_hash'`).Scan(&storedGenesis); err != nil {
		return err
	}
	if len(storedGenesis) != 32 || !bytesEqual32(storedGenesis, genesisHash) {
		return ErrGenesisMismatch
	}

	var tipHBytes, tipHashBytes []byte
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'tip_height'`).Scan(&tipHBytes); err != nil {
		return err
	}
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'tip_hash'`).Scan(&tipHashBytes); err != nil {
		return err
	}
	if len(tipHBytes) != 8 || len(tipHashBytes) != 32 {
		return errors.New("storage: corrupt tip metadata")
	}
	s.tipHeight = binary.LittleEndian.Uint64(tipHBytes)
	copy(s.tipHash[:], tipHashBytes)

	return s.loadUTXOs()
}

func (s *Store) initGenesis(genesis types.Block, genesisHash types.Hash) error {
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var netBuf [4]byte
	binary.LittleEndian.PutUint32(netBuf[:], s.networkID)
	if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('network_id', ?), ('genesis_hash', ?)`, netBuf[:], genesisHash[:]); err != nil {
		return err
	}
	if err := writeBlockTx(tx, &genesis, genesisHash); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) commitBlock(blk *types.Block, _ *ledger.UTXOSet) error {
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := writeBlockTx(tx, blk, blk.Header.Hash()); err != nil {
		return err
	}
	return tx.Commit()
}

func writeBlockTx(tx *sql.Tx, blk *types.Block, blkHash types.Hash) error {
	hBytes := encodeUint64(blk.Header.Height)
	raw := blk.MarshalCanonical()
	if _, err := tx.Exec(`INSERT INTO blocks (height, hash, raw) VALUES (?, ?, ?)`, hBytes, blkHash[:], raw); err != nil {
		return err
	}

	for i := range blk.Transactions {
		t := &blk.Transactions[i]
		isCoinbase := i == 0
		if !isCoinbase {
			for _, in := range t.Inputs {
				res, err := tx.Exec(`DELETE FROM utxos WHERE txid = ? AND vout = ?`, in.PrevOut.TxID[:], in.PrevOut.Vout)
				if err != nil {
					return err
				}
				n, err := res.RowsAffected()
				if err != nil || n != 1 {
					return fmt.Errorf("storage: expected 1 deleted utxo, got %d (err=%v)", n, err)
				}
			}
		}
		txid := t.TxID()
		cbFlag := 0
		if isCoinbase {
			cbFlag = 1
		}
		for vout, out := range t.Outputs {
			if len(out.RecipientPubKey) == 0 {
				continue
			}
			if _, err := tx.Exec(
				`INSERT INTO utxos (txid, vout, value, pubkey, height, is_coinbase) VALUES (?, ?, ?, ?, ?, ?)`,
				txid[:], vout, encodeUint64(out.Value), out.RecipientPubKey, hBytes, cbFlag,
			); err != nil {
				return err
			}
		}
	}

	if _, err := tx.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES ('tip_height', ?), ('tip_hash', ?)`, hBytes, blkHash[:]); err != nil {
		return err
	}
	return nil
}

func (s *Store) loadUTXOs() error {
	rows, err := s.db.Query(`SELECT txid, vout, value, pubkey, height, is_coinbase FROM utxos`)
	if err != nil {
		return err
	}
	defer rows.Close()

	u := ledger.NewUTXOSet()
	for rows.Next() {
		var txidBytes, valBytes, pkBytes, hBytes []byte
		var vout uint32
		var isCB int
		if err := rows.Scan(&txidBytes, &vout, &valBytes, &pkBytes, &hBytes, &isCB); err != nil {
			return err
		}
		if len(txidBytes) != 32 || len(valBytes) != 8 || len(pkBytes) != crypto.PubKeySize || len(hBytes) != 8 {
			return errors.New("storage: corrupt utxo row")
		}
		var op types.OutPoint
		copy(op.TxID[:], txidBytes)
		op.Vout = vout
		var entry ledger.UTXOEntry
		entry.Value = binary.LittleEndian.Uint64(valBytes)
		copy(entry.PubKey[:], pkBytes)
		entry.Height = binary.LittleEndian.Uint64(hBytes)
		entry.IsCoinbase = isCB != 0
		u.Insert(op, entry)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.utxo = u
	return nil
}

func encodeUint64(v uint64) []byte {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	return b[:]
}

func bytesEqual32(a []byte, b types.Hash) bool {
	if len(a) != 32 {
		return false
	}
	for i := range b {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
