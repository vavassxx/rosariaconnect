// Package indexer implements an independent, replaceable service indexer
// that reads only public blocks from any BlockSource without touching Core internals.
package indexer

import (
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/vavassxx/rosariaconnect/internal/types"
	_ "modernc.org/sqlite"
)

var ErrNotFound = errors.New("indexer: service not found")

// BlockSource is the minimal read-only chain interface needed by an independent indexer.
type BlockSource interface {
	Tip() (uint64, types.Hash)
	GetBlockByHeight(height uint64) (types.Block, error)
}

// IndexedService represents a service entry materialized by the indexer.
type IndexedService struct {
	ServiceID     types.Hash
	OwnerPubKey   []byte
	Name          string
	Version       string
	RepoURL       string
	ReleaseHash   []byte
	Summary       string
	Status        uint32
	CreatedHeight uint64
	UpdatedHeight uint64
}

// Indexer maintains an independent SQLite read model of on-chain service events.
type Indexer struct {
	mu     sync.Mutex
	db     *sql.DB
	closed bool
}

// Open opens or creates an independent indexer SQLite database at dbPath.
func Open(dbPath string) (*Indexer, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("indexer: open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	stmts := []string{
		`PRAGMA journal_mode=WAL;`,
		`PRAGMA synchronous=NORMAL;`,
		`CREATE TABLE IF NOT EXISTS idx_meta (key TEXT PRIMARY KEY, value BLOB NOT NULL);`,
		`CREATE TABLE IF NOT EXISTS idx_services (
			service_id BLOB PRIMARY KEY,
			owner_pubkey BLOB NOT NULL,
			name TEXT NOT NULL,
			version TEXT NOT NULL,
			repo_url TEXT NOT NULL,
			release_hash BLOB NOT NULL,
			summary TEXT NOT NULL,
			status INTEGER NOT NULL,
			created_height INTEGER NOT NULL,
			updated_height INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_services_name ON idx_services(name);`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	return &Indexer{db: db}, nil
}

// Close closes the indexer database.
func (idx *Indexer) Close() error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.closed || idx.db == nil {
		return nil
	}
	idx.closed = true
	return idx.db.Close()
}

// Reset wipes all indexed state so the index can be rebuilt from height 0.
func (idx *Indexer) Reset() error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	_, err := idx.db.Exec(`DELETE FROM idx_services; DELETE FROM idx_meta;`)
	return err
}

// Sync incrementally indexes blocks from src, automatically rebuilding if a reorg occurred.
func (idx *Indexer) Sync(src BlockSource) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tipH, _ := src.Tip()
	lastH, lastHash, hasLast, err := idx.lastSynced()
	if err != nil {
		return err
	}

	var startH uint64
	if hasLast {
		if lastH > tipH {
			if err := idx.wipeLocked(); err != nil {
				return err
			}
			startH = 0
		} else {
			blk, err := src.GetBlockByHeight(lastH)
			if err != nil || blk.Header.Hash() != lastHash {
				if err := idx.wipeLocked(); err != nil {
					return err
				}
				startH = 0
			} else {
				startH = lastH + 1
			}
		}
	}

	for h := startH; h <= tipH; h++ {
		blk, err := src.GetBlockByHeight(h)
		if err != nil {
			return err
		}
		if err := idx.applyBlockLocked(&blk); err != nil {
			return err
		}
	}
	return nil
}

func (idx *Indexer) wipeLocked() error {
	_, err := idx.db.Exec(`DELETE FROM idx_services; DELETE FROM idx_meta;`)
	return err
}

func (idx *Indexer) lastSynced() (uint64, types.Hash, bool, error) {
	var hBytes, hashBytes []byte
	if err := idx.db.QueryRow(`SELECT value FROM idx_meta WHERE key = 'last_height'`).Scan(&hBytes); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, types.Hash{}, false, nil
		}
		return 0, types.Hash{}, false, err
	}
	if err := idx.db.QueryRow(`SELECT value FROM idx_meta WHERE key = 'last_hash'`).Scan(&hashBytes); err != nil {
		return 0, types.Hash{}, false, err
	}
	if len(hBytes) != 8 || len(hashBytes) != 32 {
		return 0, types.Hash{}, false, errors.New("indexer: corrupt meta")
	}
	var h types.Hash
	copy(h[:], hashBytes)
	return binary.LittleEndian.Uint64(hBytes), h, true, nil
}

func (idx *Indexer) applyBlockLocked(blk *types.Block) error {
	tx, err := idx.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for i := range blk.Transactions {
		t := &blk.Transactions[i]
		switch t.Type {
		case types.TxTypeServiceAnnouncement:
			var a types.ServiceAnnouncement
			if err := a.UnmarshalCanonical(t.Payload); err != nil {
				continue
			}
			rel := a.ReleaseHash
			if rel == nil {
				rel = []byte{}
			}
			if _, err := tx.Exec(
				`INSERT OR REPLACE INTO idx_services (service_id, owner_pubkey, name, version, repo_url, release_hash, summary, status, created_height, updated_height)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				a.ServiceID[:], a.OwnerPubKey, a.Name, a.Version, a.RepoURL, rel, a.Summary,
				types.ServiceStatusActive, blk.Header.Height, blk.Header.Height,
			); err != nil {
				return err
			}
		case types.TxTypeServiceUpdate:
			var upd types.ServiceUpdate
			if err := upd.UnmarshalCanonical(t.Payload); err != nil {
				continue
			}
			rel := upd.ReleaseHash
			if rel == nil {
				rel = []byte{}
			}
			if _, err := tx.Exec(
				`UPDATE idx_services SET version = ?, repo_url = ?, release_hash = ?, summary = ?, status = ?, updated_height = ? WHERE service_id = ?`,
				upd.Version, upd.RepoURL, rel, upd.Summary, upd.Status, blk.Header.Height, upd.ServiceID[:],
			); err != nil {
				return err
			}
		}
	}

	var hBuf [8]byte
	binary.LittleEndian.PutUint64(hBuf[:], blk.Header.Height)
	blkHash := blk.Header.Hash()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO idx_meta (key, value) VALUES ('last_height', ?), ('last_hash', ?)`, hBuf[:], blkHash[:]); err != nil {
		return err
	}
	return tx.Commit()
}

// GetService returns a single indexed service by ID.
func (idx *Indexer) GetService(id types.Hash) (IndexedService, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	var s IndexedService
	var sidBytes []byte
	err := idx.db.QueryRow(
		`SELECT service_id, owner_pubkey, name, version, repo_url, release_hash, summary, status, created_height, updated_height
		 FROM idx_services WHERE service_id = ?`, id[:],
	).Scan(&sidBytes, &s.OwnerPubKey, &s.Name, &s.Version, &s.RepoURL, &s.ReleaseHash, &s.Summary, &s.Status, &s.CreatedHeight, &s.UpdatedHeight)
	if errors.Is(err, sql.ErrNoRows) {
		return IndexedService{}, ErrNotFound
	}
	if err != nil {
		return IndexedService{}, err
	}
	copy(s.ServiceID[:], sidBytes)
	return s, nil
}

// ListServices returns all indexed services ordered by creation height and name.
func (idx *Indexer) ListServices() ([]IndexedService, error) {
	return idx.SearchByName("")
}

// SearchByName returns services whose name contains query (case-insensitive).
func (idx *Indexer) SearchByName(query string) ([]IndexedService, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	rows, err := idx.db.Query(
		`SELECT service_id, owner_pubkey, name, version, repo_url, release_hash, summary, status, created_height, updated_height
		 FROM idx_services ORDER BY created_height ASC, name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	q := strings.ToLower(strings.TrimSpace(query))
	var out []IndexedService
	for rows.Next() {
		var s IndexedService
		var sidBytes []byte
		if err := rows.Scan(&sidBytes, &s.OwnerPubKey, &s.Name, &s.Version, &s.RepoURL, &s.ReleaseHash, &s.Summary, &s.Status, &s.CreatedHeight, &s.UpdatedHeight); err != nil {
			return nil, err
		}
		copy(s.ServiceID[:], sidBytes)
		if q == "" || strings.Contains(strings.ToLower(s.Name), q) {
			out = append(out, s)
		}
	}
	return out, rows.Err()
}
