// Package economics implements RosariaConnect's overflow-safe integer emission schedule,
// tail emission, public dev-reserve parameters, and multi-year chain growth simulator.
package economics

import (
	"math/big"

	"github.com/vavassxx/rosariaconnect/internal/types"
)

const (
	// BlocksPerYear assumes the 60-second target block interval (365 * 24 * 60).
	BlocksPerYear uint64 = 525_600

	// InitialBlockReward is the starting subsidy (50 RSRIA).
	InitialBlockReward uint64 = 50 * types.Coin

	// TailBlockReward is the perpetual non-zero tail emission (1 RSRIA per block).
	TailBlockReward uint64 = 1 * types.Coin

	// MainEmissionBlocks is the 8-year smooth decay window before reaching tail emission.
	MainEmissionBlocks uint64 = 8 * BlocksPerYear // 4,204,800 blocks

	// DevnetInitialReserve is the small, publicly disclosed genesis reserve for devnet testing (100,000 RSRIA).
	// Mainnet reserve size and vesting remain OPEN pending final governance review.
	DevnetInitialReserve uint64 = 100_000 * types.Coin

	// NodeRewardBps is the small block-subsidy share (2.00%) allocated to a node operator when configured.
	NodeRewardBps uint64 = 200

	// RelayRewardBps is the small block-subsidy share (1.00%) allocated to a messenger relay operator when configured.
	RelayRewardBps uint64 = 100
)

// SplitBlockSubsidy deterministically splits subsidy into miner, node-holding, and relay-holding shares
// using integer basis points (10,000 bps = 100%), guaranteeing miner + node + relay == subsidy.
func SplitBlockSubsidy(subsidy uint64, hasNode, hasRelay bool) (miner, node, relay uint64) {
	if hasNode {
		node = (subsidy/10_000)*NodeRewardBps + ((subsidy%10_000)*NodeRewardBps)/10_000
	}
	if hasRelay {
		relay = (subsidy/10_000)*RelayRewardBps + ((subsidy%10_000)*RelayRewardBps)/10_000
	}
	miner = subsidy - node - relay
	return miner, node, relay
}

// BlockSubsidy returns the deterministic consensus block reward in base units for networkID at height.
// Regtest uses a flat 50 RSRIA subsidy for deterministic testing; testnet/mainnet use the smooth
// quadratic decay curve transitioning to perpetual TailBlockReward with zero floating-point arithmetic.
func BlockSubsidy(networkID uint32, height uint64) uint64 {
	if networkID == types.NetworkRegtest {
		return InitialBlockReward
	}
	if height == 0 {
		return InitialBlockReward
	}
	if height >= MainEmissionBlocks {
		return TailBlockReward
	}
	rem := new(big.Int).SetUint64(MainEmissionBlocks - height)
	span := new(big.Int).SetUint64(MainEmissionBlocks)
	bonusRange := new(big.Int).SetUint64(InitialBlockReward - TailBlockReward)

	num := new(big.Int).Mul(bonusRange, rem)
	num.Mul(num, rem)
	den := new(big.Int).Mul(span, span)
	bonus := new(big.Int).Div(num, den)
	return TailBlockReward + bonus.Uint64()
}

// YearSnapshot summarizes projected network economics at the end of a simulated year.
type YearSnapshot struct {
	Year                 int
	Height               uint64
	EndBlockSubsidy      uint64
	CumulativeSupply     *big.Int
	AnnualNewSupply      *big.Int
	AnnualInflationBps   uint64 // basis points (100 bps = 1.00%)
	AnnualMinerFees      *big.Int
	EstimatedChainSizeMB uint64
}

// SimulateYears models emission, inflation (in integer basis points), fee revenue,
// and chain storage growth over years at avgTxPerBlock and avgTxBytes.
func SimulateYears(years int, avgTxPerBlock, avgTxBytes, avgFeePerTx uint64) []YearSnapshot {
	if years <= 0 {
		return nil
	}
	out := make([]YearSnapshot, 0, years)
	supply := new(big.Int).SetUint64(DevnetInitialReserve + InitialBlockReward)
	var totalBytes uint64

	const headerAndCoinbaseBytes uint64 = 240
	feesPerYear := new(big.Int).Mul(
		new(big.Int).SetUint64(BlocksPerYear*avgTxPerBlock),
		new(big.Int).SetUint64(avgFeePerTx),
	)

	for y := 1; y <= years; y++ {
		yearIssued := big.NewInt(0)
		var subBig big.Int
		startH := uint64(y-1)*BlocksPerYear + 1
		endH := uint64(y) * BlocksPerYear
		for h := startH; h <= endH; h++ {
			sub := BlockSubsidy(types.NetworkTestnet, h)
			yearIssued.Add(yearIssued, subBig.SetUint64(sub))
			totalBytes += headerAndCoinbaseBytes + avgTxPerBlock*avgTxBytes
		}
		supply = new(big.Int).Add(supply, yearIssued)
		inflNum := new(big.Int).Mul(yearIssued, big.NewInt(10_000))
		inflBps := new(big.Int).Div(inflNum, supply).Uint64()
		out = append(out, YearSnapshot{
			Year:                 y,
			Height:               endH,
			EndBlockSubsidy:      BlockSubsidy(types.NetworkTestnet, endH),
			CumulativeSupply:     new(big.Int).Set(supply),
			AnnualNewSupply:      yearIssued,
			AnnualInflationBps:   inflBps,
			AnnualMinerFees:      new(big.Int).Set(feesPerYear),
			EstimatedChainSizeMB: totalBytes / (1024 * 1024),
		})
	}
	return out
}
