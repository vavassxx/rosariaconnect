package daa

import (
	"math/big"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/pow"
)

func uniformTimestamps(count int, step uint64) []uint64 {
	ts := make([]uint64, count)
	ts[0] = 1765650000
	for i := 1; i < count; i++ {
		ts[i] = ts[i-1] + step
	}
	return ts
}

func TestDAATestVectorsAndSteadyState(t *testing.T) {
	p := DevnetParams()
	const startBits uint32 = 0x1d00ffff

	// Steady 60s blocks -> target must stay unchanged.
	steady := uniformTimestamps(int(p.Window), 60)
	for _, fn := range []func([]uint64, uint32, Params) (uint32, error){
		AdjustBitcoinStyle, AdjustTrimmedWindow, AdjustMedianStep,
	} {
		got, err := fn(steady, startBits, p)
		if err != nil {
			t.Fatalf("steady DAA error: %v", err)
		}
		if got != startBits {
			t.Fatalf("steady DAA changed bits: got 0x%08x, want 0x%08x", got, startBits)
		}
	}

	// Deterministic test vectors for 50% hashrate drop (120s blocks).
	half := uniformTimestamps(int(p.Window), 120)
	gotTrimmed, err := AdjustTrimmedWindow(half, startBits, p)
	if err != nil {
		t.Fatalf("AdjustTrimmedWindow: %v", err)
	}
	if gotTrimmed != 0x1d01fffe {
		t.Fatalf("trimmed vector mismatch: got 0x%08x, want 0x1d01fffe", gotTrimmed)
	}
}

func TestDAASimulations(t *testing.T) {
	p := DevnetParams()
	const startBits uint32 = 0x1c0fffff

	// 1. Sudden 50%, 80%, and 95% hashrate drops (block times 120s, 300s, 1200s).
	for _, step := range []uint64{120, 300, 1200} {
		ts := uniformTimestamps(int(p.Window), step)
		nextBits, err := AdjustTrimmedWindow(ts, startBits, p)
		if err != nil {
			t.Fatalf("drop step=%d: %v", step, err)
		}
		if pow.CompactToTarget(nextBits).Cmp(pow.CompactToTarget(startBits)) <= 0 {
			t.Fatalf("expected easier target after hashrate drop (step=%d)", step)
		}
		if pow.CompactToTarget(nextBits).Cmp(pow.CompactToTarget(p.PowLimitBits)) > 0 {
			t.Fatalf("target exceeded powLimit")
		}
	}

	// 2. Sudden 10x hashrate spike (6s blocks).
	fast := uniformTimestamps(int(p.Window), 6)
	harderBits, err := AdjustTrimmedWindow(fast, startBits, p)
	if err != nil {
		t.Fatalf("10x spike: %v", err)
	}
	if pow.CompactToTarget(harderBits).Cmp(pow.CompactToTarget(startBits)) >= 0 {
		t.Fatalf("expected harder target after 10x hashrate spike")
	}

	// 3. Diurnal oscillation (alternating 45s day / 75s night blocks -> mean 60s).
	diurnal := make([]uint64, p.Window)
	diurnal[0] = 1765650000
	for i := 1; i < int(p.Window); i++ {
		if i%2 == 0 {
			diurnal[i] = diurnal[i-1] + 45
		} else {
			diurnal[i] = diurnal[i-1] + 75
		}
	}
	diurnalBits, err := AdjustTrimmedWindow(diurnal, startBits, p)
	if err != nil {
		t.Fatalf("diurnal: %v", err)
	}
	// Diurnal oscillation with odd number of intervals (59) must stay within 2% of startBits.
	gotTarget := pow.CompactToTarget(diurnalBits)
	wantTarget := pow.CompactToTarget(startBits)
	diff := new(big.Int).Sub(gotTarget, wantTarget)
	diff.Abs(diff)
	maxDiff := new(big.Int).Div(wantTarget, big.NewInt(50)) // 2%
	if diff.Cmp(maxDiff) > 0 {
		t.Fatalf("diurnal oscillation shifted target >2%%: got 0x%08x, want ~0x%08x", diurnalBits, startBits)
	}

	// 4. Timestamp manipulation: attacker stretches the last timestamp by +10,000s.
	// TrimmedWindow must ignore the outlier and keep startBits; BitcoinStyle gets skewed.
	manip := uniformTimestamps(int(p.Window), 60)
	manip[len(manip)-1] += 10000
	trimmedManip, err := AdjustTrimmedWindow(manip, startBits, p)
	if err != nil {
		t.Fatalf("AdjustTrimmedWindow manip: %v", err)
	}
	if trimmedManip != startBits {
		t.Fatalf("AdjustTrimmedWindow was skewed by single outlier: got 0x%08x, want 0x%08x", trimmedManip, startBits)
	}
	btcManip, err := AdjustBitcoinStyle(manip, startBits, p)
	if err != nil {
		t.Fatalf("AdjustBitcoinStyle manip: %v", err)
	}
	if btcManip == startBits {
		t.Fatalf("expected AdjustBitcoinStyle to be skewed by endpoint manipulation")
	}

	// 5. Overflow resistance: huge uint64 timestamps and intervals must not wrap or panic.
	huge := make([]uint64, p.Window)
	for i := range huge {
		huge[i] = uint64(i) * (1 << 56)
	}
	for _, fn := range []func([]uint64, uint32, Params) (uint32, error){
		AdjustBitcoinStyle, AdjustTrimmedWindow, AdjustMedianStep,
	} {
		got, err := fn(huge, startBits, p)
		if err != nil {
			t.Fatalf("huge timestamps failed: %v", err)
		}
		if pow.CompactToTarget(got).Cmp(pow.CompactToTarget(p.PowLimitBits)) > 0 {
			t.Fatalf("huge timestamps exceeded powLimit")
		}
	}
}
