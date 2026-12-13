// Package pow implements the regtest placeholder Proof-of-Work (sha256d)
// and compact target helpers.
package pow

import (
	"crypto/sha256"
	"errors"
	"math/big"

	"github.com/vavassxx/rosariaconnect/internal/types"
)

// RegtestBits is an easy compact target (~50% pass rate per nonce) for regtest.
const RegtestBits uint32 = 0x207fffff

// ErrInvalidPoW is returned when a block header does not satisfy its target.
var ErrInvalidPoW = errors.New("pow: header hash exceeds target")

// CompactToTarget converts a Bitcoin-style compact 32-bit target to a big.Int.
func CompactToTarget(bits uint32) *big.Int {
	exponent := bits >> 24
	mantissa := bits & 0x007fffff
	t := new(big.Int).SetUint64(uint64(mantissa))
	if exponent <= 3 {
		t.Rsh(t, uint(8*(3-exponent)))
	} else {
		t.Lsh(t, uint(8*(exponent-3)))
	}
	if bits&0x00800000 != 0 {
		t.Neg(t)
	}
	return t
}

// HashSHA256d computes double-SHA256 over the canonical block header bytes.
func HashSHA256d(h *types.BlockHeader) [32]byte {
	raw := h.MarshalCanonical()
	first := sha256.Sum256(raw)
	return sha256.Sum256(first[:])
}

// Check verifies that the sha256d digest of h is <= target(h.Bits).
func Check(h *types.BlockHeader) error {
	target := CompactToTarget(h.Bits)
	if target.Sign() <= 0 {
		return ErrInvalidPoW
	}
	digest := HashSHA256d(h)
	val := new(big.Int).SetBytes(digest[:])
	if val.Cmp(target) > 0 {
		return ErrInvalidPoW
	}
	return nil
}

// Solve increments h.Nonce until Check(h) succeeds.
func Solve(h *types.BlockHeader) {
	target := CompactToTarget(h.Bits)
	var val big.Int
	for {
		digest := HashSHA256d(h)
		val.SetBytes(digest[:])
		if val.Cmp(target) <= 0 {
			return
		}
		h.Nonce++
	}
}
