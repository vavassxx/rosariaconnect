// Package storage provides crash-safe SQLite persistence for RosariaConnect blocks,
// UTXO state, chainwork index, undo logs, and atomic chain reorganizations.
package storage

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"sync"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/daa"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
	_ "modernc.org/sqlite"
)

const currentDBSchemaVersion = 4

var (
	ErrUnsupportedSchema = errors.New("storage: unsupported database schema version")
	ErrNetworkMismatch   = errors.New("storage: database network_id mismatch")
	ErrGenesisMismatch   = errors.New("storage: database genesis hash mismatch")
	ErrInvalidChainLink  = errors.New("storage: block does not link to known chain")
	ErrDuplicateBlock    = errors.New("storage: block already exists")
	ErrInvalidDifficulty = errors.New("storage: block bits do not match DAA target")
	ErrInvalidTimestamp  = errors.New("storage: block timestamp precedes parent")
	ErrBlockPruned       = errors.New("storage: block body pruned")
	ErrNotFound          = errors.New("storage: not found")
)

// Options configures consensus PoW, DAA, emission subsidy, and bounded storage on Store.
type Options struct {
	PoWFunc          pow.HashFunc
	DAAParams        *daa.Params
	SubsidyFn        func(height uint64) uint64
	KeepRecentBlocks uint64 // 0 = archive mode (keep all block bodies)
}

// Store manages persistent chain state in SQLite with a single-writer lock.
type Store struct {
	mu               sync.Mutex
	db               *sql.DB
	closed           bool
	networkID        uint32
	powFn            pow.HashFunc
	daaParams        *daa.Params
	subsidyFn        func(height uint64) uint64
	keepRecentBlocks uint64
	tipHeight        uint64
	tipHash          types.Hash
	tipWork          *big.Int
	utxo             *ledger.UTXOSet
}

// Open opens or initializes a RosariaConnect SQLite database at dbPath with default regtest PoW.
func Open(dbPath string, networkID uint32, genesis types.Block, genesisReward uint64) (*Store, error) {
	return OpenWithOptions(dbPath, networkID, genesis, genesisReward, Options{})
}

// OpenWithOptions opens or initializes a RosariaConnect SQLite database with custom PoW/DAA rules.
func OpenWithOptions(dbPath string, networkID uint32, genesis types.Block, genesisReward uint64, opts Options) (*Store, error) {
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
	db.SetMaxOpenConns(1)

	if err := configurePragmas(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	powFn := opts.PoWFunc
	if powFn == nil {
		powFn = pow.HashSHA256d
	}
	s := &Store{
		db:               db,
		networkID:        networkID,
		powFn:            powFn,
		daaParams:        opts.DAAParams,
		subsidyFn:        opts.SubsidyFn,
		keepRecentBlocks: opts.KeepRecentBlocks,
		tipWork:          new(big.Int),
		utxo:             ledger.NewUTXOSet(),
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
	if s.closed || s.db == nil {
		return nil
	}
	s.closed = true
	return s.db.Close()
}

// Tip returns the current active chain height and block hash.
func (s *Store) Tip() (uint64, types.Hash) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tipHeight, s.tipHash
}

// TipWork returns a copy of the cumulative chainwork of the active tip.
func (s *Store) TipWork() *big.Int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return new(big.Int).Set(s.tipWork)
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

// GetService returns an on-chain ServiceRecord if registered.
func (s *Store) GetService(id types.Hash) (ledger.ServiceRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.utxo.GetService(id)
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
	return s.utxo.ValidateTxAtHeight(tx, s.networkID, s.tipHeight+1)
}

// ApplyBlock indexes blk and, if it extends the active tip or creates a heavier branch,
// atomically validates and switches the active chain and UTXO state.
func (s *Store) ApplyBlock(blk *types.Block, blockReward uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if blk.Header.NetworkID != s.networkID {
		return fmt.Errorf("%w: got %d, want %d", ErrNetworkMismatch, blk.Header.NetworkID, s.networkID)
	}
	if err := pow.CheckWith(&blk.Header, s.powFn); err != nil {
		return err
	}
	blkHash := blk.Header.Hash()
	work, err := pow.BlockWork(blk.Header.Bits)
	if err != nil {
		return err
	}

	var exists int
	if err := s.db.QueryRow(`SELECT 1 FROM block_index WHERE hash = ?`, blkHash[:]).Scan(&exists); err == nil {
		return ErrDuplicateBlock
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	prevHeight, prevWork, prevInMain, err := s.getIndexMeta(blk.Header.PreviousHash)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("%w: unknown parent %x", ErrInvalidChainLink, blk.Header.PreviousHash)
		}
		return err
	}
	if blk.Header.Height != prevHeight+1 {
		return fmt.Errorf("%w: got height=%d, want %d", ErrInvalidChainLink, blk.Header.Height, prevHeight+1)
	}
	if s.daaParams != nil {
		if err := s.validateDAA(blk); err != nil {
			return err
		}
	}
	if s.subsidyFn != nil {
		blockReward = s.subsidyFn(blk.Header.Height)
	}

	newWork := new(big.Int).Add(prevWork, work)

	// Fast path: extends current active tip.
	if blk.Header.PreviousHash == s.tipHash {
		staged := s.utxo.Clone()
		undoData := buildUndo(staged, blk)
		svcUndoData, err := buildServiceUndo(staged, blk)
		if err != nil {
			return err
		}
		assetUndoData, err := buildAssetUndo(staged, blk)
		if err != nil {
			return err
		}
		if err := staged.ApplyBlock(blk, s.networkID, blockReward); err != nil {
			return err
		}
		if err := s.commitExtend(blk, blkHash, newWork, undoData, svcUndoData, assetUndoData, staged); err != nil {
			return err
		}
		s.utxo = staged
		s.tipHeight = blk.Header.Height
		s.tipHash = blkHash
		s.tipWork = newWork
		if s.keepRecentBlocks > 0 {
			_, _ = s.pruneLocked(s.keepRecentBlocks)
		}
		return nil
	}

	// Side branch with <= work: validate structural integrity before indexing.
	if newWork.Cmp(s.tipWork) <= 0 {
		if err := validateBlockStructure(blk); err != nil {
			return err
		}
		_, err := s.db.Exec(
			`INSERT INTO block_index (hash, height, prev_hash, chainwork, raw, in_main) VALUES (?, ?, ?, ?, ?, 0)`,
			blkHash[:], encodeUint64(blk.Header.Height), blk.Header.PreviousHash[:], encodeWork(newWork), blk.MarshalCanonical(),
		)
		return err
	}

	// Side branch has strictly greater cumulative work -> reorg!
	_ = prevInMain
	return s.reorgTo(blk, blkHash, newWork, blockReward)
}

func validateBlockStructure(blk *types.Block) error {
	if blk.Header.Version != types.CurrentSchemaVersion {
		return fmt.Errorf("%w: block version %d", ledger.ErrVersionMismatch, blk.Header.Version)
	}
	if len(blk.Transactions) == 0 {
		return fmt.Errorf("%w: empty block", ledger.ErrInvalidBlock)
	}
	if w := weight.BlockWeight(blk); w > weight.MaxBlockWeightCeiling {
		return fmt.Errorf("%w: block weight %d > %d", ledger.ErrWeightExceeded, w, weight.MaxBlockWeightCeiling)
	}
	txids := make([]types.Hash, len(blk.Transactions))
	seenTx := make(map[types.Hash]struct{}, len(blk.Transactions))
	for i := range blk.Transactions {
		id := blk.Transactions[i].TxID()
		if _, dup := seenTx[id]; dup {
			return fmt.Errorf("%w: duplicate txid %x", ledger.ErrInvalidBlock, id)
		}
		seenTx[id] = struct{}{}
		txids[i] = id
	}
	if want := types.ComputeMerkleRoot(blk.Header.NetworkID, blk.Header.Version, txids); blk.Header.MerkleRoot != want {
		return fmt.Errorf("%w: merkle root mismatch", ledger.ErrInvalidBlock)
	}
	return nil
}

// FilterBlockTxs validates and applies candidate transactions sequentially against a cloned
// UTXO/Service/Asset snapshot at tipHeight+1, skipping any transaction that conflicts with
// an earlier selected transaction or would overflow totalFees.
func (s *Store) FilterBlockTxs(candidates []types.Tx) ([]types.Tx, uint64) {
	s.mu.Lock()
	staged := s.utxo.Clone()
	netID := s.networkID
	nextH := s.tipHeight + 1
	s.mu.Unlock()

	var selected []types.Tx
	var totalFees uint64
	seen := make(map[types.Hash]struct{}, len(candidates))
	for i := range candidates {
		cand := candidates[i]
		id := cand.TxID()
		if _, dup := seen[id]; dup {
			continue
		}
		fee, err := staged.ApplyTxAtHeight(&cand, netID, nextH)
		if err != nil {
			continue
		}
		sum, carry := bits.Add64(totalFees, fee, 0)
		if carry != 0 {
			continue
		}
		seen[id] = struct{}{}
		selected = append(selected, cand)
		totalFees = sum
	}
	return selected, totalFees
}

func (s *Store) expectedBitsForChild(parentHash types.Hash, childHeight uint64) (uint32, uint64, error) {
	var prevRaw []byte
	if err := s.db.QueryRow(`SELECT raw FROM block_index WHERE hash = ?`, parentHash[:]).Scan(&prevRaw); err != nil {
		return 0, 0, err
	}
	var prevBlk types.Block
	if err := prevBlk.UnmarshalCanonical(prevRaw); err != nil {
		return 0, 0, err
	}
	wantBits := prevBlk.Header.Bits
	if s.daaParams != nil && daa.IsAdjustmentHeight(childHeight, s.daaParams.Window) {
		p := *s.daaParams
		timestamps := make([]uint64, p.Window)
		curHash := parentHash
		for i := int(p.Window) - 1; i >= 0; i-- {
			var raw []byte
			if err := s.db.QueryRow(`SELECT raw FROM block_index WHERE hash = ?`, curHash[:]).Scan(&raw); err != nil {
				return 0, 0, err
			}
			var b types.Block
			if err := b.UnmarshalCanonical(raw); err != nil {
				return 0, 0, err
			}
			timestamps[i] = b.Header.Timestamp
			curHash = b.Header.PreviousHash
		}
		var err error
		wantBits, err = daa.AdjustTrimmedWindow(timestamps, prevBlk.Header.Bits, p)
		if err != nil {
			return 0, 0, err
		}
	}
	return wantBits, prevBlk.Header.Timestamp, nil
}

// ExpectedNextBits returns the consensus target bits and minimum timestamp for the next block on top of tip.
func (s *Store) ExpectedNextBits() (uint32, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.expectedBitsForChild(s.tipHash, s.tipHeight+1)
}

// MaxFutureBlockTime bounds how far ahead of local wall-clock time a block timestamp may be (2 hours).
const MaxFutureBlockTime uint64 = 2 * 3600

func (s *Store) validateDAA(blk *types.Block) error {
	wantBits, prevTS, err := s.expectedBitsForChild(blk.Header.PreviousHash, blk.Header.Height)
	if err != nil {
		return err
	}
	if blk.Header.Timestamp < prevTS {
		return fmt.Errorf("%w: %d < %d", ErrInvalidTimestamp, blk.Header.Timestamp, prevTS)
	}
	maxTS := uint64(time.Now().Unix()) + MaxFutureBlockTime
	if blk.Header.Timestamp > maxTS {
		return fmt.Errorf("%w: %d exceeds future limit %d", ErrInvalidTimestamp, blk.Header.Timestamp, maxTS)
	}
	if blk.Header.Bits != wantBits {
		return fmt.Errorf("%w: got 0x%08x, want 0x%08x", ErrInvalidDifficulty, blk.Header.Bits, wantBits)
	}
	return nil
}

func (s *Store) getIndexMeta(h types.Hash) (height uint64, work *big.Int, inMain bool, err error) {
	var hBytes, wBytes []byte
	var mainFlag int
	err = s.db.QueryRow(`SELECT height, chainwork, in_main FROM block_index WHERE hash = ?`, h[:]).Scan(&hBytes, &wBytes, &mainFlag)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, false, ErrNotFound
	}
	if err != nil {
		return 0, nil, false, err
	}
	if len(hBytes) != 8 || len(wBytes) != 32 {
		return 0, nil, false, errors.New("storage: corrupt block_index row")
	}
	return binary.LittleEndian.Uint64(hBytes), new(big.Int).SetBytes(wBytes), mainFlag != 0, nil
}

func (s *Store) commitExtend(blk *types.Block, blkHash types.Hash, newWork *big.Int, undoData, svcUndoData, assetUndoData []byte, staged *ledger.UTXOSet) error {
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`INSERT INTO block_index (hash, height, prev_hash, chainwork, raw, in_main) VALUES (?, ?, ?, ?, ?, 1)`,
		blkHash[:], encodeUint64(blk.Header.Height), blk.Header.PreviousHash[:], encodeWork(newWork), blk.MarshalCanonical(),
	); err != nil {
		return err
	}
	if err := connectBlockTx(tx, blk, blkHash, newWork, undoData, svcUndoData, assetUndoData, staged); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) reorgTo(newTip *types.Block, newTipHash types.Hash, newTipWork *big.Int, blockReward uint64) error {
	// Walk back from newTip.PreviousHash until we hit an in_main block (the LCA).
	type indexedBlock struct {
		blk  types.Block
		hash types.Hash
		work *big.Int
	}
	var toConnect []indexedBlock
	toConnect = append(toConnect, indexedBlock{blk: *newTip, hash: newTipHash, work: newTipWork})

	curHash := newTip.Header.PreviousHash
	var lcaHeight uint64
	for {
		var hBytes, prevBytes, wBytes, raw []byte
		var inMain int
		err := s.db.QueryRow(`SELECT height, prev_hash, chainwork, raw, in_main FROM block_index WHERE hash = ?`, curHash[:]).
			Scan(&hBytes, &prevBytes, &wBytes, &raw, &inMain)
		if err != nil {
			return err
		}
		h := binary.LittleEndian.Uint64(hBytes)
		if inMain != 0 {
			lcaHeight = h
			break
		}
		var b types.Block
		if err := b.UnmarshalCanonical(raw); err != nil {
			return err
		}
		toConnect = append(toConnect, indexedBlock{
			blk:  b,
			hash: curHash,
			work: new(big.Int).SetBytes(wBytes),
		})
		copy(curHash[:], prevBytes)
	}
	// Reverse toConnect so it runs from LCA+1 to newTip.
	for i, j := 0, len(toConnect)-1; i < j; i, j = i+1, j-1 {
		toConnect[i], toConnect[j] = toConnect[j], toConnect[i]
	}

	// Collect active blocks to disconnect from s.tipHeight down to lcaHeight+1.
	var toDisconnect []indexedBlock
	for h := s.tipHeight; h > lcaHeight; h-- {
		var hashBytes, raw []byte
		err := s.db.QueryRow(`SELECT hash, raw FROM blocks WHERE height = ?`, encodeUint64(h)).Scan(&hashBytes, &raw)
		if err != nil {
			return err
		}
		var b types.Block
		if err := b.UnmarshalCanonical(raw); err != nil {
			return err
		}
		var bh types.Hash
		copy(bh[:], hashBytes)
		toDisconnect = append(toDisconnect, indexedBlock{blk: b, hash: bh})
	}

	staged := s.utxo.Clone()
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Store the new tip block in block_index (initially in_main=0, updated on connect).
	if _, err := tx.Exec(
		`INSERT INTO block_index (hash, height, prev_hash, chainwork, raw, in_main) VALUES (?, ?, ?, ?, ?, 0)`,
		newTipHash[:], encodeUint64(newTip.Header.Height), newTip.Header.PreviousHash[:], encodeWork(newTipWork), newTip.MarshalCanonical(),
	); err != nil {
		return err
	}

	for i := range toDisconnect {
		if err := disconnectBlockTx(tx, staged, &toDisconnect[i].blk, toDisconnect[i].hash); err != nil {
			return err
		}
	}

	for i := range toConnect {
		item := &toConnect[i]
		undoData := buildUndo(staged, &item.blk)
		svcUndoData, err := buildServiceUndo(staged, &item.blk)
		if err != nil {
			return err
		}
		assetUndoData, err := buildAssetUndo(staged, &item.blk)
		if err != nil {
			return err
		}
		reward := blockReward
		if s.subsidyFn != nil {
			reward = s.subsidyFn(item.blk.Header.Height)
		}
		if err := staged.ApplyBlock(&item.blk, s.networkID, reward); err != nil {
			return fmt.Errorf("reorg connect height %d: %w", item.blk.Header.Height, err)
		}
		if err := connectBlockTx(tx, &item.blk, item.hash, item.work, undoData, svcUndoData, assetUndoData, staged); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE block_index SET in_main = 1 WHERE hash = ?`, item.hash[:]); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}

	s.utxo = staged
	s.tipHeight = newTip.Header.Height
	s.tipHash = newTipHash
	s.tipWork = newTipWork
	return nil
}

// GetBlockByHeight loads and canonically decodes a block on the active chain at height.
func (s *Store) GetBlockByHeight(height uint64) (types.Block, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var raw []byte
	err := s.db.QueryRow(`SELECT raw FROM blocks WHERE height = ?`, encodeUint64(height)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		if height > 0 && height < s.tipHeight {
			var idxCount int
			if qErr := s.db.QueryRow(`SELECT COUNT(1) FROM block_index WHERE height = ? AND in_main = 1`, encodeUint64(height)).Scan(&idxCount); qErr == nil && idxCount > 0 {
				return types.Block{}, ErrBlockPruned
			}
		}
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

// PruneOldBlocks deletes verified historical block bodies and undo logs older than
// keepRecent blocks from the tip (preserving genesis and UTXO/service state).
func (s *Store) PruneOldBlocks(keepRecent uint64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pruneLocked(keepRecent)
}

func (s *Store) pruneLocked(keepRecent uint64) (int64, error) {
	if keepRecent == 0 || s.tipHeight <= keepRecent {
		return 0, nil
	}
	cutoff := s.tipHeight - keepRecent
	rows, err := s.db.Query(`SELECT height, hash FROM blocks`)
	if err != nil {
		return 0, err
	}
	type target struct {
		hBytes []byte
		hash   []byte
	}
	var toPrune []target
	for rows.Next() {
		var hb, hashb []byte
		if err := rows.Scan(&hb, &hashb); err != nil {
			rows.Close()
			return 0, err
		}
		if len(hb) == 8 {
			h := binary.LittleEndian.Uint64(hb)
			if h > 0 && h <= cutoff {
				toPrune = append(toPrune, target{hBytes: hb, hash: hashb})
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(toPrune) == 0 {
		return 0, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var pruned int64
	for _, item := range toPrune {
		// Reclaim full block body from block_index while preserving the canonical header
		// so DAA timestamp lookups remain functional at any prune depth.
		var raw []byte
		if qErr := tx.QueryRow(`SELECT raw FROM blocks WHERE height = ?`, item.hBytes).Scan(&raw); qErr == nil && len(raw) > 0 {
			var b types.Block
			if b.UnmarshalCanonical(raw) == nil {
				hdrOnly := (&types.Block{Header: b.Header}).MarshalCanonical()
				if _, err := tx.Exec(`UPDATE block_index SET raw = ? WHERE hash = ? AND in_main = 1`, hdrOnly, item.hash); err != nil {
					return 0, err
				}
			}
		}
		res, err := tx.Exec(`DELETE FROM blocks WHERE height = ?`, item.hBytes)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		pruned += n
		if _, err := tx.Exec(`DELETE FROM undo WHERE hash = ?`, item.hash); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`DELETE FROM service_undo WHERE hash = ?`, item.hash); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`DELETE FROM asset_undo WHERE hash = ?`, item.hash); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return pruned, nil
}

// GetBlockByHash loads and canonically decodes any indexed block by its header hash.
func (s *Store) GetBlockByHash(h types.Hash) (types.Block, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var raw []byte
	err := s.db.QueryRow(`SELECT raw FROM block_index WHERE hash = ?`, h[:]).Scan(&raw)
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
	if len(blk.Transactions) == 0 {
		return types.Block{}, ErrBlockPruned
	}
	return blk, nil
}

// GetHeaderByHeight loads a main-chain block header at height even when its block body was pruned.
func (s *Store) GetHeaderByHeight(height uint64) (types.BlockHeader, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var raw []byte
	err := s.db.QueryRow(`SELECT raw FROM block_index WHERE height = ? AND in_main = 1`, encodeUint64(height)).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return types.BlockHeader{}, ErrNotFound
	}
	if err != nil {
		return types.BlockHeader{}, err
	}
	var blk types.Block
	if err := blk.UnmarshalCanonical(raw); err != nil {
		return types.BlockHeader{}, err
	}
	return blk.Header, nil
}

// GetHeaderByHash loads any indexed block header by hash even when its block body was pruned.
func (s *Store) GetHeaderByHash(h types.Hash) (types.BlockHeader, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var raw []byte
	err := s.db.QueryRow(`SELECT raw FROM block_index WHERE hash = ?`, h[:]).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return types.BlockHeader{}, ErrNotFound
	}
	if err != nil {
		return types.BlockHeader{}, err
	}
	var blk types.Block
	if err := blk.UnmarshalCanonical(raw); err != nil {
		return types.BlockHeader{}, err
	}
	return blk.Header, nil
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
	if ver == currentDBSchemaVersion {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if ver == 0 {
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
		}
		for _, stmt := range stmts {
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("storage: migrate v1: %w", err)
			}
		}
		ver = 1
	}

	if ver == 1 {
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS block_index (
				hash BLOB PRIMARY KEY,
				height BLOB NOT NULL,
				prev_hash BLOB NOT NULL,
				chainwork BLOB NOT NULL,
				raw BLOB NOT NULL,
				in_main INTEGER NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS undo (
				hash BLOB PRIMARY KEY,
				data BLOB NOT NULL
			);`,
		}
		for _, stmt := range stmts {
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("storage: migrate v2: %w", err)
			}
		}
		if err := backfillIndexFromBlocks(tx); err != nil {
			return fmt.Errorf("storage: backfill v2: %w", err)
		}
		ver = 2
	}

	if ver == 2 {
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS services (
				service_id BLOB PRIMARY KEY,
				owner_pubkey BLOB NOT NULL,
				name TEXT NOT NULL,
				version TEXT NOT NULL,
				repo_url TEXT NOT NULL,
				release_hash BLOB NOT NULL,
				summary TEXT NOT NULL,
				status INTEGER NOT NULL,
				created_height BLOB NOT NULL,
				updated_height BLOB NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS service_undo (
				hash BLOB PRIMARY KEY,
				data BLOB NOT NULL
			);`,
		}
		for _, stmt := range stmts {
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("storage: migrate v3: %w", err)
			}
		}
		ver = 3
	}

	if ver == 3 {
		stmts := []string{
			`ALTER TABLE utxos ADD COLUMN asset_id BLOB NOT NULL DEFAULT X'0000000000000000000000000000000000000000000000000000000000000000';`,
			`CREATE TABLE IF NOT EXISTS assets (
				asset_id BLOB PRIMARY KEY,
				creator_pub BLOB NOT NULL,
				issuer_pub BLOB NOT NULL,
				name TEXT NOT NULL,
				symbol TEXT NOT NULL,
				decimals INTEGER NOT NULL,
				supply BLOB NOT NULL,
				max_supply BLOB NOT NULL,
				auth_active INTEGER NOT NULL,
				metadata_hash BLOB NOT NULL,
				created_height BLOB NOT NULL
			);`,
			`CREATE TABLE IF NOT EXISTS asset_undo (
				hash BLOB PRIMARY KEY,
				data BLOB NOT NULL
			);`,
		}
		for _, stmt := range stmts {
			if _, err := tx.Exec(stmt); err != nil {
				return fmt.Errorf("storage: migrate v4: %w", err)
			}
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d;`, currentDBSchemaVersion)); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func backfillIndexFromBlocks(tx *sql.Tx) error {
	rows, err := tx.Query(`SELECT hash, raw FROM blocks`)
	if err != nil {
		return err
	}
	type rowData struct {
		hash types.Hash
		blk  types.Block
		raw  []byte
	}
	var all []rowData
	for rows.Next() {
		var hBytes, raw []byte
		if err := rows.Scan(&hBytes, &raw); err != nil {
			rows.Close()
			return err
		}
		var b types.Block
		if err := b.UnmarshalCanonical(raw); err != nil {
			rows.Close()
			return err
		}
		var h types.Hash
		copy(h[:], hBytes)
		all = append(all, rowData{hash: h, blk: b, raw: raw})
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	// Sort by height ascending to accumulate chainwork.
	for i := 0; i < len(all); i++ {
		for j := i + 1; j < len(all); j++ {
			if all[j].blk.Header.Height < all[i].blk.Header.Height {
				all[i], all[j] = all[j], all[i]
			}
		}
	}
	cumWork := new(big.Int)
	for _, r := range all {
		w, err := pow.BlockWork(r.blk.Header.Bits)
		if err != nil {
			return err
		}
		cumWork = new(big.Int).Add(cumWork, w)
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO block_index (hash, height, prev_hash, chainwork, raw, in_main) VALUES (?, ?, ?, ?, ?, 1)`,
			r.hash[:], encodeUint64(r.blk.Header.Height), r.blk.Header.PreviousHash[:], encodeWork(cumWork), r.raw,
		); err != nil {
			return err
		}
	}
	if len(all) > 0 {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES ('tip_work', ?)`, encodeWork(cumWork)); err != nil {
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
		genWork, err := pow.BlockWork(genesis.Header.Bits)
		if err != nil {
			return err
		}
		if err := s.initGenesis(genesis, genesisHash, genWork); err != nil {
			return err
		}
		s.utxo = staged
		s.tipHeight = 0
		s.tipHash = genesisHash
		s.tipWork = genWork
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

	var tipHBytes, tipHashBytes, tipWorkBytes []byte
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'tip_height'`).Scan(&tipHBytes); err != nil {
		return err
	}
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'tip_hash'`).Scan(&tipHashBytes); err != nil {
		return err
	}
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'tip_work'`).Scan(&tipWorkBytes); err != nil {
		return err
	}
	if len(tipHBytes) != 8 || len(tipHashBytes) != 32 || len(tipWorkBytes) != 32 {
		return errors.New("storage: corrupt tip metadata")
	}
	s.tipHeight = binary.LittleEndian.Uint64(tipHBytes)
	copy(s.tipHash[:], tipHashBytes)
	s.tipWork = new(big.Int).SetBytes(tipWorkBytes)

	if err := s.loadUTXOs(); err != nil {
		return err
	}
	if err := s.loadServices(); err != nil {
		return err
	}
	return s.loadAssets()
}

func (s *Store) initGenesis(genesis types.Block, genesisHash types.Hash, genWork *big.Int) error {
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
	if _, err := tx.Exec(
		`INSERT INTO block_index (hash, height, prev_hash, chainwork, raw, in_main) VALUES (?, ?, ?, ?, ?, 1)`,
		genesisHash[:], encodeUint64(0), genesis.Header.PreviousHash[:], encodeWork(genWork), genesis.MarshalCanonical(),
	); err != nil {
		return err
	}
	if err := connectBlockTx(tx, &genesis, genesisHash, genWork, encodeUndo(nil), []byte("[]"), []byte("[]"), nil); err != nil {
		return err
	}
	return tx.Commit()
}

func connectBlockTx(tx *sql.Tx, blk *types.Block, blkHash types.Hash, cumWork *big.Int, undoData, svcUndoData, assetUndoData []byte, staged *ledger.UTXOSet) error {
	hBytes := encodeUint64(blk.Header.Height)
	raw := blk.MarshalCanonical()
	if _, err := tx.Exec(`INSERT INTO blocks (height, hash, raw) VALUES (?, ?, ?)`, hBytes, blkHash[:], raw); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO undo (hash, data) VALUES (?, ?)`, blkHash[:], undoData); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO service_undo (hash, data) VALUES (?, ?)`, blkHash[:], svcUndoData); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO asset_undo (hash, data) VALUES (?, ?)`, blkHash[:], assetUndoData); err != nil {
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
				`INSERT INTO utxos (txid, vout, value, pubkey, height, is_coinbase, asset_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
				txid[:], vout, encodeUint64(out.Value), out.RecipientPubKey, hBytes, cbFlag, out.AssetID[:],
			); err != nil {
				return err
			}
		}
		if staged != nil && (t.Type == types.TxTypeServiceAnnouncement || t.Type == types.TxTypeServiceUpdate) {
			if sid, ok := extractServiceID(t); ok {
				if rec, found := staged.GetService(sid); found {
					if err := upsertServiceTx(tx, &rec); err != nil {
						return err
					}
				}
			}
		}
		if err := applyAssetBlockTx(tx, staged, t); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(
		`INSERT OR REPLACE INTO meta (key, value) VALUES ('tip_height', ?), ('tip_hash', ?), ('tip_work', ?)`,
		hBytes, blkHash[:], encodeWork(cumWork),
	); err != nil {
		return err
	}
	return nil
}

func disconnectBlockTx(tx *sql.Tx, staged *ledger.UTXOSet, blk *types.Block, blkHash types.Hash) error {
	var undoData []byte
	if err := tx.QueryRow(`SELECT data FROM undo WHERE hash = ?`, blkHash[:]).Scan(&undoData); err != nil {
		return fmt.Errorf("storage: missing undo for %x: %w", blkHash, err)
	}
	spent, err := decodeUndo(undoData)
	if err != nil {
		return err
	}

	// Remove outputs created by this block.
	for i := range blk.Transactions {
		t := &blk.Transactions[i]
		txid := t.TxID()
		for vout, out := range t.Outputs {
			if len(out.RecipientPubKey) == 0 {
				continue
			}
			op := types.OutPoint{TxID: txid, Vout: uint32(vout)}
			staged.Remove(op)
			if _, err := tx.Exec(`DELETE FROM utxos WHERE txid = ? AND vout = ?`, txid[:], vout); err != nil {
				return err
			}
		}
	}

	// Restore outputs spent by this block.
	for _, s := range spent {
		staged.Insert(s.OutPoint, s.Entry)
		cbFlag := 0
		if s.Entry.IsCoinbase {
			cbFlag = 1
		}
		if _, err := tx.Exec(
			`INSERT INTO utxos (txid, vout, value, pubkey, height, is_coinbase, asset_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			s.OutPoint.TxID[:], s.OutPoint.Vout, encodeUint64(s.Entry.Value), s.Entry.PubKey[:], encodeUint64(s.Entry.Height), cbFlag, s.Entry.AssetID[:],
		); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`DELETE FROM blocks WHERE height = ?`, encodeUint64(blk.Header.Height)); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE block_index SET in_main = 0 WHERE hash = ?`, blkHash[:]); err != nil {
		return err
	}

	// Restore or remove service records touched by this block.
	var svcUndoBytes []byte
	if err := tx.QueryRow(`SELECT data FROM service_undo WHERE hash = ?`, blkHash[:]).Scan(&svcUndoBytes); err == nil {
		var items []serviceUndoItem
		if err := json.Unmarshal(svcUndoBytes, &items); err != nil {
			return err
		}
		for i := len(items) - 1; i >= 0; i-- {
			it := items[i]
			if !it.Existed {
				staged.RemoveService(it.ServiceID)
				if _, err := tx.Exec(`DELETE FROM services WHERE service_id = ?`, it.ServiceID[:]); err != nil {
					return err
				}
			} else {
				staged.InsertService(it.Record)
				if err := upsertServiceTx(tx, &it.Record); err != nil {
					return err
				}
			}
		}
	}
	return restoreAssetUndoTx(tx, staged, blkHash)
}

type serviceUndoItem struct {
	ServiceID types.Hash           `json:"service_id"`
	Existed   bool                 `json:"existed"`
	Record    ledger.ServiceRecord `json:"record"`
}

func extractServiceID(tx *types.Tx) (types.Hash, bool) {
	switch tx.Type {
	case types.TxTypeServiceAnnouncement:
		var a types.ServiceAnnouncement
		if err := a.UnmarshalCanonical(tx.Payload); err == nil {
			return a.ServiceID, true
		}
	case types.TxTypeServiceUpdate:
		var upd types.ServiceUpdate
		if err := upd.UnmarshalCanonical(tx.Payload); err == nil {
			return upd.ServiceID, true
		}
	}
	return types.Hash{}, false
}

func buildServiceUndo(preBlock *ledger.UTXOSet, blk *types.Block) ([]byte, error) {
	var items []serviceUndoItem
	for i := 1; i < len(blk.Transactions); i++ {
		tx := &blk.Transactions[i]
		if tx.Type != types.TxTypeServiceAnnouncement && tx.Type != types.TxTypeServiceUpdate {
			continue
		}
		sid, ok := extractServiceID(tx)
		if !ok {
			continue
		}
		rec, existed := preBlock.GetService(sid)
		items = append(items, serviceUndoItem{
			ServiceID: sid,
			Existed:   existed,
			Record:    rec,
		})
	}
	return json.Marshal(items)
}

func upsertServiceTx(tx *sql.Tx, r *ledger.ServiceRecord) error {
	relHash := r.ReleaseHash
	if relHash == nil {
		relHash = []byte{}
	}
	_, err := tx.Exec(
		`INSERT OR REPLACE INTO services (service_id, owner_pubkey, name, version, repo_url, release_hash, summary, status, created_height, updated_height)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ServiceID[:], r.OwnerPubKey[:], r.Name, r.Version, r.RepoURL, relHash, r.Summary, r.Status,
		encodeUint64(r.CreatedHeight), encodeUint64(r.UpdatedHeight),
	)
	return err
}

func (s *Store) loadServices() error {
	rows, err := s.db.Query(`SELECT service_id, owner_pubkey, name, version, repo_url, release_hash, summary, status, created_height, updated_height FROM services`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var sidBytes, pkBytes, relHash, chBytes, uhBytes []byte
		var rec ledger.ServiceRecord
		if err := rows.Scan(&sidBytes, &pkBytes, &rec.Name, &rec.Version, &rec.RepoURL, &relHash, &rec.Summary, &rec.Status, &chBytes, &uhBytes); err != nil {
			return err
		}
		if len(sidBytes) != 32 || len(pkBytes) != crypto.PubKeySize || len(chBytes) != 8 || len(uhBytes) != 8 {
			return errors.New("storage: corrupt service row")
		}
		copy(rec.ServiceID[:], sidBytes)
		copy(rec.OwnerPubKey[:], pkBytes)
		rec.ReleaseHash = relHash
		rec.CreatedHeight = binary.LittleEndian.Uint64(chBytes)
		rec.UpdatedHeight = binary.LittleEndian.Uint64(uhBytes)
		s.utxo.InsertService(rec)
	}
	return rows.Err()
}

func buildUndo(preBlock *ledger.UTXOSet, blk *types.Block) []byte {
	var spent []ledger.OwnedUTXO
	for i := 1; i < len(blk.Transactions); i++ {
		for _, in := range blk.Transactions[i].Inputs {
			if e, ok := preBlock.Get(in.PrevOut); ok {
				spent = append(spent, ledger.OwnedUTXO{OutPoint: in.PrevOut, Entry: e})
			}
		}
	}
	return encodeUndo(spent)
}

const (
	undoRecordSizeV1 = 32 + 4 + 8 + crypto.PubKeySize + 8 + 1
	undoRecordSize   = undoRecordSizeV1 + 32
)

func encodeUndo(spent []ledger.OwnedUTXO) []byte {
	buf := make([]byte, 4+len(spent)*undoRecordSize)
	binary.LittleEndian.PutUint32(buf[:4], uint32(len(spent)))
	off := 4
	for _, s := range spent {
		copy(buf[off:off+32], s.OutPoint.TxID[:])
		off += 32
		binary.LittleEndian.PutUint32(buf[off:off+4], s.OutPoint.Vout)
		off += 4
		binary.LittleEndian.PutUint64(buf[off:off+8], s.Entry.Value)
		off += 8
		copy(buf[off:off+crypto.PubKeySize], s.Entry.PubKey[:])
		off += crypto.PubKeySize
		binary.LittleEndian.PutUint64(buf[off:off+8], s.Entry.Height)
		off += 8
		if s.Entry.IsCoinbase {
			buf[off] = 1
		}
		off++
		copy(buf[off:off+32], s.Entry.AssetID[:])
		off += 32
	}
	return buf
}

func decodeUndo(buf []byte) ([]ledger.OwnedUTXO, error) {
	if len(buf) < 4 {
		return nil, errors.New("storage: truncated undo header")
	}
	count := binary.LittleEndian.Uint32(buf[:4])
	hasAssetID := true
	switch uint64(len(buf)) {
	case 4 + uint64(count)*undoRecordSize:
		hasAssetID = true
	case 4 + uint64(count)*undoRecordSizeV1:
		hasAssetID = false
	default:
		return nil, errors.New("storage: corrupt undo length")
	}
	out := make([]ledger.OwnedUTXO, count)
	off := 4
	for i := uint32(0); i < count; i++ {
		copy(out[i].OutPoint.TxID[:], buf[off:off+32])
		off += 32
		out[i].OutPoint.Vout = binary.LittleEndian.Uint32(buf[off : off+4])
		off += 4
		out[i].Entry.Value = binary.LittleEndian.Uint64(buf[off : off+8])
		off += 8
		copy(out[i].Entry.PubKey[:], buf[off:off+crypto.PubKeySize])
		off += crypto.PubKeySize
		out[i].Entry.Height = binary.LittleEndian.Uint64(buf[off : off+8])
		off += 8
		out[i].Entry.IsCoinbase = buf[off] != 0
		off++
		if hasAssetID {
			copy(out[i].Entry.AssetID[:], buf[off:off+32])
			off += 32
		}
	}
	return out, nil
}

func (s *Store) loadUTXOs() error {
	rows, err := s.db.Query(`SELECT txid, vout, value, pubkey, height, is_coinbase, asset_id FROM utxos`)
	if err != nil {
		return err
	}
	defer rows.Close()

	u := ledger.NewUTXOSet()
	for rows.Next() {
		var txidBytes, valBytes, pkBytes, hBytes, aidBytes []byte
		var vout uint32
		var isCB int
		if err := rows.Scan(&txidBytes, &vout, &valBytes, &pkBytes, &hBytes, &isCB, &aidBytes); err != nil {
			return err
		}
		if len(txidBytes) != 32 || len(valBytes) != 8 || len(pkBytes) != crypto.PubKeySize || len(hBytes) != 8 || len(aidBytes) != 32 {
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
		copy(entry.AssetID[:], aidBytes)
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

func encodeWork(w *big.Int) []byte {
	buf := make([]byte, 32)
	w.FillBytes(buf)
	return buf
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
