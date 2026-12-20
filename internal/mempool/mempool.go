// Package mempool implements transaction pool policy, conflict detection,
// fee-rate prioritization, eviction, and fee estimation.
package mempool

import (
	"bytes"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"sync"

	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
)

var (
	ErrAlreadyInPool   = errors.New("mempool: transaction already in pool")
	ErrMempoolConflict = errors.New("mempool: input already spent by another pooled tx")
	ErrFeeTooLow       = errors.New("mempool: fee below minimum relay fee")
	ErrTxTooHeavy      = errors.New("mempool: transaction weight exceeds policy limit")
	ErrMempoolFull     = errors.New("mempool: pool full and tx fee-rate too low")
)

// TxValidator validates a transaction against the active UTXO state.
type TxValidator interface {
	ValidateTx(tx *types.Tx) (fee uint64, burned uint64, err error)
}

// Config configures mempool policy limits.
type Config struct {
	MinRelayFeePerWeight uint64
	MaxTxWeight          uint64
	MaxPoolBytes         uint64
}

// DefaultConfig returns sensible regtest/devnet mempool policy defaults.
func DefaultConfig() Config {
	return Config{
		MinRelayFeePerWeight: 1000, // 1000 base units per weight unit
		MaxTxWeight:          weight.MaxTxWeight,
		MaxPoolBytes:         16 * 1024 * 1024,
	}
}

// Entry holds a validated pooled transaction and its policy metadata.
type Entry struct {
	Tx     types.Tx
	TxID   types.Hash
	Fee    uint64
	Weight uint64
	Bytes  uint64
}

// Pool stores unconfirmed transactions ordered by fee-rate policy.
type Pool struct {
	mu         sync.RWMutex
	cfg        Config
	entries    map[types.Hash]*Entry
	spent      map[types.OutPoint]types.Hash
	totalBytes uint64
}

// New creates a new mempool with cfg.
func New(cfg Config) *Pool {
	if cfg.MaxTxWeight == 0 {
		cfg.MaxTxWeight = weight.MaxTxWeight
	}
	if cfg.MaxPoolBytes == 0 {
		cfg.MaxPoolBytes = 16 * 1024 * 1024
	}
	return &Pool{
		cfg:     cfg,
		entries: make(map[types.Hash]*Entry),
		spent:   make(map[types.OutPoint]types.Hash),
	}
}

// Len returns the number of transactions currently in the pool.
func (p *Pool) Len() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.entries)
}

// Contains reports whether txid is in the pool.
func (p *Pool) Contains(txid types.Hash) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	_, ok := p.entries[txid]
	return ok
}

// Add validates tx against validator and policy rules, inserting it into the pool.
func (p *Pool) Add(tx *types.Tx, validator TxValidator) error {
	txid := tx.TxID()
	rawLen := uint64(len(tx.MarshalCanonical()))
	w := weight.TxWeight(tx)
	if w > p.cfg.MaxTxWeight {
		return fmt.Errorf("%w: %d > %d", ErrTxTooHeavy, w, p.cfg.MaxTxWeight)
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.entries[txid]; exists {
		return ErrAlreadyInPool
	}
	for _, in := range tx.Inputs {
		if _, conflict := p.spent[in.PrevOut]; conflict {
			return ErrMempoolConflict
		}
	}

	fee, _, err := validator.ValidateTx(tx)
	if err != nil {
		return err
	}

	hi, minFee := bits.Mul64(p.cfg.MinRelayFeePerWeight, w)
	if hi > 0 || fee < minFee {
		return fmt.Errorf("%w: fee=%d min=%d", ErrFeeTooLow, fee, minFee)
	}
	if rawLen > p.cfg.MaxPoolBytes {
		return ErrMempoolFull
	}

	entry := &Entry{
		Tx:     *tx,
		TxID:   txid,
		Fee:    fee,
		Weight: w,
		Bytes:  rawLen,
	}
	p.insertLocked(entry)

	if p.totalBytes > p.cfg.MaxPoolBytes {
		evictedNew := p.evictLocked(txid)
		if evictedNew {
			return ErrMempoolFull
		}
	}
	return nil
}

func (p *Pool) insertLocked(e *Entry) {
	p.entries[e.TxID] = e
	p.totalBytes += e.Bytes
	for _, in := range e.Tx.Inputs {
		p.spent[in.PrevOut] = e.TxID
	}
}

func (p *Pool) removeLocked(txid types.Hash) {
	e, ok := p.entries[txid]
	if !ok {
		return
	}
	for _, in := range e.Tx.Inputs {
		if owner, found := p.spent[in.PrevOut]; found && owner == txid {
			delete(p.spent, in.PrevOut)
		}
	}
	p.totalBytes -= e.Bytes
	delete(p.entries, txid)
}

func (p *Pool) evictLocked(justAdded types.Hash) (evictedJustAdded bool) {
	all := p.sortedEntriesAsc()
	for _, e := range all {
		if p.totalBytes <= p.cfg.MaxPoolBytes {
			break
		}
		p.removeLocked(e.TxID)
		if e.TxID == justAdded {
			evictedJustAdded = true
		}
	}
	return evictedJustAdded
}

// SelectForBlock returns up to maxBlockWeight worth of transactions ordered by descending fee-rate.
func (p *Pool) SelectForBlock(maxBlockWeight uint64) []types.Tx {
	p.mu.RLock()
	defer p.mu.RUnlock()

	all := p.sortedEntriesAsc()
	var selected []types.Tx
	var usedWeight uint64
	for i := len(all) - 1; i >= 0; i-- {
		e := all[i]
		sum, carry := bits.Add64(usedWeight, e.Weight, 0)
		if carry != 0 || sum > maxBlockWeight {
			continue
		}
		selected = append(selected, e.Tx)
		usedWeight = sum
	}
	return selected
}

// RemoveConfirmed removes confirmed transactions and any pooled transactions
// whose inputs conflict with confirmed transactions.
func (p *Pool) RemoveConfirmed(txs []types.Tx) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for i := range txs {
		txid := txs[i].TxID()
		p.removeLocked(txid)
		for _, in := range txs[i].Inputs {
			if owner, conflict := p.spent[in.PrevOut]; conflict {
				p.removeLocked(owner)
			}
		}
	}
}

// Revalidate re-checks all pooled transactions against validator and drops invalid ones (e.g. after reorg).
func (p *Pool) Revalidate(validator TxValidator) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for id, e := range p.entries {
		if _, _, err := validator.ValidateTx(&e.Tx); err != nil {
			p.removeLocked(id)
		}
	}
}

// MinRelayFeePerWeight returns the policy floor in base units per weight unit.
func (p *Pool) MinRelayFeePerWeight() uint64 {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.cfg.MinRelayFeePerWeight
}

// EstimateFeeRate returns the integer fee-rate (base units per weight unit)
// needed for inclusion in the next block of blockWeightLimit, never below MinRelayFeePerWeight.
func (p *Pool) EstimateFeeRate(blockWeightLimit uint64) uint64 {
	p.mu.RLock()
	minRate := p.cfg.MinRelayFeePerWeight
	p.mu.RUnlock()
	const sampleWeight uint64 = 1000
	est := p.EstimateFee(sampleWeight, blockWeightLimit)
	if est == ^uint64(0) {
		return minRate
	}
	rate := (est + sampleWeight - 1) / sampleWeight
	if rate < minRate {
		return minRate
	}
	return rate
}

// EstimateFee estimates the fee required for a transaction of targetWeight to be included
// in the next block of blockWeightLimit, using integer arithmetic.
func (p *Pool) EstimateFee(targetWeight, blockWeightLimit uint64) uint64 {
	if targetWeight == 0 {
		return 0
	}
	p.mu.RLock()
	defer p.mu.RUnlock()

	minHi, minTotal := bits.Mul64(p.cfg.MinRelayFeePerWeight, targetWeight)
	if minHi > 0 {
		return ^uint64(0)
	}

	all := p.sortedEntriesAsc()
	var queuedWeight uint64
	for _, e := range all {
		queuedWeight += e.Weight
	}
	if blockWeightLimit == 0 || queuedWeight < blockWeightLimit {
		return minTotal
	}

	// Find the marginal transaction that barely fits into blockWeightLimit from the top.
	var acc uint64
	var marginal *Entry
	for i := len(all) - 1; i >= 0; i-- {
		acc += all[i].Weight
		marginal = all[i]
		if acc >= blockWeightLimit {
			break
		}
	}
	if marginal == nil || marginal.Weight == 0 {
		return minTotal
	}

	// Scale marginal fee to targetWeight with a +10% (11/10) integer buffer.
	hi, prod := bits.Mul64(marginal.Fee, targetWeight)
	if hi > 0 {
		return ^uint64(0)
	}
	est := (prod / marginal.Weight)
	est = est + est/10 + 1
	if est < minTotal {
		return minTotal
	}
	return est
}

func (p *Pool) sortedEntriesAsc() []*Entry {
	all := make([]*Entry, 0, len(p.entries))
	for _, e := range p.entries {
		all = append(all, e)
	}
	sort.Slice(all, func(i, j int) bool {
		cmp := cmpFeeRate(all[i].Fee, all[i].Weight, all[j].Fee, all[j].Weight)
		if cmp != 0 {
			return cmp < 0
		}
		// Deterministic tie-breaker by TxID descending so higher-priority pops from end deterministically.
		return bytes.Compare(all[i].TxID[:], all[j].TxID[:]) > 0
	})
	return all
}

func cmpFeeRate(feeA, weightA, feeB, weightB uint64) int {
	hi1, lo1 := bits.Mul64(feeA, weightB)
	hi2, lo2 := bits.Mul64(feeB, weightA)
	if hi1 != hi2 {
		if hi1 < hi2 {
			return -1
		}
		return 1
	}
	if lo1 != lo2 {
		if lo1 < lo2 {
			return -1
		}
		return 1
	}
	return 0
}
