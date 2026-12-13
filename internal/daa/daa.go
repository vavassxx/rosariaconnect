// Package daa implements periodic Difficulty Adjustment Algorithm (DAA) candidates
// using pure integer arithmetic for RosariaConnect.
package daa

import (
	"errors"
	"math/big"
	"sort"

	"github.com/vavassxx/rosariaconnect/internal/pow"
)

var (
	ErrInvalidWindow = errors.New("daa: invalid timestamp window")
	ErrInvalidParams = errors.New("daa: invalid DAA parameters")
)

// Params defines periodic DAA parameters.
type Params struct {
	TargetBlockTime     uint64
	Window              uint64
	MaxAdjustmentFactor uint64
	PowLimitBits        uint32
}

// DevnetParams returns the periodic DAA parameters for devnet testing (60s target, 60-block window).
func DevnetParams() Params {
	return Params{
		TargetBlockTime:     60,
		Window:              60,
		MaxAdjustmentFactor: 4,
		PowLimitBits:        pow.RegtestBits,
	}
}

// IsAdjustmentHeight reports whether difficulty recalculates at height.
func IsAdjustmentHeight(height, window uint64) bool {
	return window > 0 && height > 0 && height%window == 0
}

func validateInputs(timestamps []uint64, p Params) (uint64, error) {
	if p.TargetBlockTime == 0 || p.Window < 2 || p.MaxAdjustmentFactor == 0 {
		return 0, ErrInvalidParams
	}
	if uint64(len(timestamps)) != p.Window {
		return 0, ErrInvalidWindow
	}
	return (p.Window - 1) * p.TargetBlockTime, nil
}

func scaleTarget(prevBits uint32, actualTimespan, targetTimespan uint64, p Params) (uint32, error) {
	prevTarget := pow.CompactToTarget(prevBits)
	powLimit := pow.CompactToTarget(p.PowLimitBits)
	if prevTarget.Sign() <= 0 || powLimit.Sign() <= 0 {
		return 0, ErrInvalidParams
	}

	minSpan := targetTimespan / p.MaxAdjustmentFactor
	if minSpan == 0 {
		minSpan = 1
	}
	maxSpan := targetTimespan * p.MaxAdjustmentFactor
	if actualTimespan < minSpan {
		actualTimespan = minSpan
	}
	if actualTimespan > maxSpan {
		actualTimespan = maxSpan
	}

	next := new(big.Int).Mul(prevTarget, new(big.Int).SetUint64(actualTimespan))
	next.Div(next, new(big.Int).SetUint64(targetTimespan))
	if next.Sign() <= 0 {
		next.SetInt64(1)
	}
	if next.Cmp(powLimit) > 0 {
		next.Set(powLimit)
	}
	return pow.TargetToCompact(next), nil
}

func sortedDeltas(timestamps []uint64) []uint64 {
	deltas := make([]uint64, len(timestamps)-1)
	for i := 1; i < len(timestamps); i++ {
		if timestamps[i] > timestamps[i-1] {
			deltas[i-1] = timestamps[i] - timestamps[i-1]
		}
	}
	sort.Slice(deltas, func(i, j int) bool { return deltas[i] < deltas[j] })
	return deltas
}

// AdjustBitcoinStyle computes the next compact target using total window elapsed time.
func AdjustBitcoinStyle(timestamps []uint64, prevBits uint32, p Params) (uint32, error) {
	targetSpan, err := validateInputs(timestamps, p)
	if err != nil {
		return 0, err
	}
	var actual uint64
	if timestamps[len(timestamps)-1] > timestamps[0] {
		actual = timestamps[len(timestamps)-1] - timestamps[0]
	}
	return scaleTarget(prevBits, actual, targetSpan, p)
}

// AdjustTrimmedWindow computes the next compact target by trimming the lowest and highest 20%
// of inter-block intervals in the window to resist timestamp manipulation.
func AdjustTrimmedWindow(timestamps []uint64, prevBits uint32, p Params) (uint32, error) {
	targetSpan, err := validateInputs(timestamps, p)
	if err != nil {
		return 0, err
	}
	deltas := sortedDeltas(timestamps)
	trim := len(deltas) / 5
	kept := deltas[trim : len(deltas)-trim]
	var sum uint64
	for _, d := range kept {
		sum += d
	}
	actual := (sum * uint64(len(deltas))) / uint64(len(kept))
	return scaleTarget(prevBits, actual, targetSpan, p)
}

// AdjustMedianStep computes the next compact target from the median inter-block interval.
func AdjustMedianStep(timestamps []uint64, prevBits uint32, p Params) (uint32, error) {
	targetSpan, err := validateInputs(timestamps, p)
	if err != nil {
		return 0, err
	}
	deltas := sortedDeltas(timestamps)
	median := deltas[len(deltas)/2]
	actual := median * uint64(len(deltas))
	return scaleTarget(prevBits, actual, targetSpan, p)
}
