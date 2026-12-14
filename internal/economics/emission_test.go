package economics

import (
	"math/big"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/types"
)

func TestEmissionCurveInvariantsAndVectors(t *testing.T) {
	// Regtest stays flat at 50 RSRIA.
	if got := BlockSubsidy(types.NetworkRegtest, 10_000_000); got != InitialBlockReward {
		t.Fatalf("regtest subsidy=%d, want %d", got, InitialBlockReward)
	}

	// Testnet/Mainnet monotonically decreases until MainEmissionBlocks, then stays at TailBlockReward forever.
	prev := BlockSubsidy(types.NetworkTestnet, 0)
	for _, h := range []uint64{1, 1000, BlocksPerYear, 4 * BlocksPerYear, MainEmissionBlocks} {
		cur := BlockSubsidy(types.NetworkTestnet, h)
		if cur > prev {
			t.Fatalf("emission increased at height %d: %d > %d", h, cur, prev)
		}
		if cur < TailBlockReward {
			t.Fatalf("emission dropped below tail at height %d: %d", h, cur)
		}
		prev = cur
	}

	// Exact midpoint check (h = MainEmissionBlocks / 2): bonus = 49 / 4 = 12.25 RSRIA -> 13.25 RSRIA.
	mid := BlockSubsidy(types.NetworkTestnet, MainEmissionBlocks/2)
	wantMid := TailBlockReward + (InitialBlockReward-TailBlockReward)/4
	if mid != wantMid {
		t.Fatalf("midpoint subsidy=%d, want %d", mid, wantMid)
	}

	// Tail emission never drops to zero even at year 100.
	if tail := BlockSubsidy(types.NetworkTestnet, 100*BlocksPerYear); tail != TailBlockReward {
		t.Fatalf("year 100 tail=%d, want %d", tail, TailBlockReward)
	}
}

func TestTenYearSimulation(t *testing.T) {
	snaps := SimulateYears(10, 20, 220, types.Coin/100)
	if len(snaps) != 10 {
		t.Fatalf("expected 10 snapshots, got %d", len(snaps))
	}
	y1 := snaps[0]
	y10 := snaps[9]
	if y1.CumulativeSupply.Sign() <= 0 || y10.CumulativeSupply.Cmp(y1.CumulativeSupply) <= 0 {
		t.Fatalf("supply must grow perpetually without cap: y1=%s y10=%s", y1.CumulativeSupply, y10.CumulativeSupply)
	}
	if y10.EndBlockSubsidy != TailBlockReward {
		t.Fatalf("expected year 10 subsidy == TailBlockReward (%d), got %d", TailBlockReward, y10.EndBlockSubsidy)
	}
	if y10.AnnualInflationBps == 0 || y10.AnnualInflationBps > 500 {
		t.Fatalf("unexpected year 10 inflation bps: %d", y10.AnnualInflationBps)
	}
	coinBig := new(big.Int).SetUint64(types.Coin)
	t.Logf("Y1: supply=%s RSRIA, infl=%d bps, size=%d MB",
		new(big.Int).Div(y1.CumulativeSupply, coinBig), y1.AnnualInflationBps, y1.EstimatedChainSizeMB)
	t.Logf("Y10: supply=%s RSRIA, infl=%d bps, size=%d MB",
		new(big.Int).Div(y10.CumulativeSupply, coinBig), y10.AnnualInflationBps, y10.EstimatedChainSizeMB)
}

func TestSplitBlockSubsidy(t *testing.T) {
	m, n, r := SplitBlockSubsidy(InitialBlockReward, true, true)
	if m+n+r != InitialBlockReward {
		t.Fatalf("sum mismatch: %d+%d+%d != %d", m, n, r, InitialBlockReward)
	}
	if n != 1*types.Coin || r != 500_000_000_000 {
		t.Fatalf("unexpected split: miner=%d node=%d relay=%d", m, n, r)
	}
	mOnly, nZero, rZero := SplitBlockSubsidy(TailBlockReward, false, false)
	if mOnly != TailBlockReward || nZero != 0 || rZero != 0 {
		t.Fatalf("unexpected no-split: %d %d %d", mOnly, nZero, rZero)
	}
}
