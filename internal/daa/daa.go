// Package daa implements periodic Difficulty Adjustment Algorithm (DAA) candidates
// using overflow-safe arbitrary-precision integer arithmetic for RosariaConnect.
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

func validateInputs(timestamps []uint64, p Params) (*big.Int, error) {
	if p.TargetBlockTime == 0 || p.Window < 2 || p.MaxAdjustmentFactor == 0 {
		return nil, ErrInvalidParams
	}
	if uint64(len(timestamps)) != p.Window {
		return nil, ErrInvalidWindow
	}
	// (Window - 1) * TargetBlockTime computed in big.Int to avoid uint64 overflow.
	targetSpan := new(big.Int).Mul(
		new(big.Int).SetUint64(p.Window-1),
		new(big.Int).SetUint64(p.TargetBlockTime),
	)
	return targetSpan, nil
}

func scaleTarget(prevBits uint32, actualSpan, targetSpan *big.Int, p Params) (uint32, error) {
	prevTarget := pow.CompactToTarget(prevBits)
	powLimit := pow.CompactToTarget(p.PowLimitBits)
	if prevTarget.Sign() <= 0 || powLimit.Sign() <= 0 {
		return 0, ErrInvalidParams
	}

	factor := new(big.Int).SetUint64(p.MaxAdjustmentFactor)
	minSpan := new(big.Int).Div(targetSpan, factor)
	if minSpan.Sign() <= 0 {
		minSpan = big.NewInt(1)
	}
	maxSpan := new(big.Int).Mul(targetSpan, factor)

	clamped := new(big.Int).Set(actualSpan)
	if clamped.Cmp(minSpan) < 0 {
		clamped.Set(minSpan)
	}
	if clamped.Cmp(maxSpan) > 0 {
		clamped.Set(maxSpan)
	}

	next := new(big.Int).Mul(prevTarget, clamped)
	next.Div(next, targetSpan)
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
	actual := big.NewInt(0)
	if timestamps[len(timestamps)-1] > timestamps[0] {
		actual.SetUint64(timestamps[len(timestamps)-1] - timestamps[0])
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

	sum := big.NewInt(0)
	var tmp big.Int
	for _, d := range kept {
		sum.Add(sum, tmp.SetUint64(d))
	}
	actual := new(big.Int).Mul(sum, big.NewInt(int64(len(deltas))))
	actual.Div(actual, big.NewInt(int64(len(kept))))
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
	actual := new(big.Int).Mul(new(big.Int).SetUint64(median), big.NewInt(int64(len(deltas))))
	return scaleTarget(prevBits, actual, targetSpan, p)
}
