// Package weight implements transaction weight calculation and dynamic block weight
// limits with growth-rate protection using pure integer arithmetic.
package weight

import (
	"math/bits"
	"sort"

	"github.com/vavassxx/rosariaconnect/internal/types"
)

const (
	// SigVerifyWeight accounts for the CPU cost of verifying each Schnorr signature.
	SigVerifyWeight uint64 = 100

	// MinBlockWeight is the floor for the dynamic block weight limit.
	MinBlockWeight uint64 = 200_000

	// MaxBlockWeightCeiling is the hard consensus/policy ceiling to bound chain growth.
	MaxBlockWeightCeiling uint64 = 4_000_000

	// MaxTxWeight bounds a single transaction's weight.
	MaxTxWeight uint64 = 100_000
)

// TxWeight computes the integer weight of tx from its canonical byte size and signature count.
func TxWeight(tx *types.Tx) uint64 {
	base := uint64(len(tx.MarshalCanonical()))
	sigCost := uint64(len(tx.Inputs)) * SigVerifyWeight
	sum, carry := bits.Add64(base, sigCost, 0)
	if carry != 0 {
		return ^uint64(0)
	}
	return sum
}

// BlockWeight computes the total weight of all transactions in blk.
func BlockWeight(blk *types.Block) uint64 {
	var total uint64
	for i := range blk.Transactions {
		w := TxWeight(&blk.Transactions[i])
		sum, carry := bits.Add64(total, w, 0)
		if carry != 0 {
			return ^uint64(0)
		}
		total = sum
	}
	return total
}

// NextBlockWeightLimit computes the next block weight limit from recent block weights
// with a hard ceiling and a max +/-12.5% (1/8) step constraint per update.
func NextBlockWeightLimit(prevLimit uint64, recentWeights []uint64) uint64 {
	if prevLimit < MinBlockWeight {
		prevLimit = MinBlockWeight
	}
	if prevLimit > MaxBlockWeightCeiling {
		prevLimit = MaxBlockWeightCeiling
	}
	if len(recentWeights) == 0 {
		return prevLimit
	}

	sorted := make([]uint64, len(recentWeights))
	copy(sorted, recentWeights)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	median := sorted[len(sorted)/2]

	// Target is 2x median usage, clamped to [MinBlockWeight, MaxBlockWeightCeiling].
	target, carry := bits.Add64(median, median, 0)
	if carry != 0 || target > MaxBlockWeightCeiling {
		target = MaxBlockWeightCeiling
	}
	if target < MinBlockWeight {
		target = MinBlockWeight
	}

	// Guard against sudden spikes or collapses: limit change to 1/8 of prevLimit.
	maxStep := prevLimit / 8
	if maxStep == 0 {
		maxStep = 1
	}
	if target > prevLimit+maxStep {
		target = prevLimit + maxStep
	} else if prevLimit > maxStep && target < prevLimit-maxStep {
		target = prevLimit - maxStep
	}
	if target < MinBlockWeight {
		return MinBlockWeight
	}
	if target > MaxBlockWeightCeiling {
		return MaxBlockWeightCeiling
	}
	return target
}
