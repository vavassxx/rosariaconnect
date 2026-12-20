// Package pow implements Proof-of-Work hash functions, compact target helpers,
// and verification/solving primitives for RosariaConnect.
package pow

import (
	"crypto/sha256"
	"errors"
	"math/big"
	"sync/atomic"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/scrypt"
)

// RegtestBits is an easy compact target (~50% pass rate per nonce) for regtest.
const RegtestBits uint32 = 0x207fffff

// Devnet Argon2id profile parameters (16 MiB, 1 pass, 1 lane).
const (
	Argon2idTime    uint32 = 1
	Argon2idMemKiB  uint32 = 16 * 1024
	Argon2idThreads uint8  = 1
)

// ErrInvalidPoW is returned when a block header does not satisfy its target.
var ErrInvalidPoW = errors.New("pow: header hash exceeds target")

// HashFunc computes a 32-byte PoW digest for a block header.
type HashFunc func(h *types.BlockHeader) [32]byte

// CompactToTarget converts a Bitcoin-style compact 32-bit target to a big.Int.
// Exponents above 34 are rejected to prevent unbounded memory allocation on crafted bits.
func CompactToTarget(bits uint32) *big.Int {
	exponent := bits >> 24
	mantissa := bits & 0x007fffff
	if exponent > 34 {
		return new(big.Int)
	}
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

// TargetToCompact converts a positive big.Int target to a Bitcoin-style compact 32-bit representation.
func TargetToCompact(target *big.Int) uint32 {
	if target == nil || target.Sign() <= 0 {
		return 0
	}
	b := target.Bytes()
	size := uint32(len(b))
	var compact uint32
	if size <= 3 {
		compact = uint32(target.Uint64()) << (8 * (3 - size))
	} else {
		bn := new(big.Int).Rsh(target, uint(8*(size-3)))
		compact = uint32(bn.Uint64())
	}
	if compact&0x00800000 != 0 {
		compact >>= 8
		size++
	}
	return compact | (size << 24)
}

var two256 = new(big.Int).Lsh(big.NewInt(1), 256)

// BlockWork computes floor(2^256 / (target + 1)) for compact bits.
func BlockWork(bits uint32) (*big.Int, error) {
	target := CompactToTarget(bits)
	if target.Sign() <= 0 || target.Cmp(two256) >= 0 {
		return nil, ErrInvalidPoW
	}
	denom := new(big.Int).Add(target, big.NewInt(1))
	return new(big.Int).Div(two256, denom), nil
}

var (
	powHashesTotal         atomic.Uint64
	powHashDurationNsTotal atomic.Uint64
)

// TelemetrySnapshot returns cumulative PoW hash count and total hashing duration in nanoseconds.
func TelemetrySnapshot() (hashes uint64, durationNs uint64) {
	return powHashesTotal.Load(), powHashDurationNsTotal.Load()
}

// HashSHA256d computes double-SHA256 over the canonical block header bytes (regtest placeholder).
func HashSHA256d(h *types.BlockHeader) [32]byte {
	start := time.Now()
	raw := h.MarshalCanonical()
	first := sha256.Sum256(raw)
	out := sha256.Sum256(first[:])
	powHashesTotal.Add(1)
	powHashDurationNsTotal.Add(uint64(time.Since(start).Nanoseconds()))
	return out
}

// HashArgon2idParams computes a domain-separated Argon2id PoW digest for h.
func HashArgon2idParams(h *types.BlockHeader, timeCost, memKiB uint32, threads uint8) [32]byte {
	start := time.Now()
	salt := []byte(crypto.DomainTag(h.NetworkID, h.Version, "pow-argon2id"))
	key := argon2.IDKey(h.MarshalCanonical(), salt, timeCost, memKiB, threads, 32)
	var out [32]byte
	copy(out[:], key)
	powHashesTotal.Add(1)
	powHashDurationNsTotal.Add(uint64(time.Since(start).Nanoseconds()))
	return out
}

// HashArgon2id computes the default devnet Argon2id PoW digest (16 MiB, t=1, p=1).
func HashArgon2id(h *types.BlockHeader) [32]byte {
	return HashArgon2idParams(h, Argon2idTime, Argon2idMemKiB, Argon2idThreads)
}

// HashScryptParams computes a domain-separated scrypt PoW digest for h.
func HashScryptParams(h *types.BlockHeader, n, r, p int) ([32]byte, error) {
	salt := []byte(crypto.DomainTag(h.NetworkID, h.Version, "pow-scrypt"))
	key, err := scrypt.Key(h.MarshalCanonical(), salt, n, r, p, 32)
	if err != nil {
		return [32]byte{}, err
	}
	var out [32]byte
	copy(out[:], key)
	return out, nil
}

// CheckWith verifies that fn(h) <= target(h.Bits) and target < 2^256.
func CheckWith(h *types.BlockHeader, fn HashFunc) error {
	target := CompactToTarget(h.Bits)
	if target.Sign() <= 0 || target.Cmp(two256) >= 0 {
		return ErrInvalidPoW
	}
	digest := fn(h)
	val := new(big.Int).SetBytes(digest[:])
	if val.Cmp(target) > 0 {
		return ErrInvalidPoW
	}
	return nil
}

// SolveWith increments h.Nonce until CheckWith(h, fn) succeeds.
func SolveWith(h *types.BlockHeader, fn HashFunc) {
	target := CompactToTarget(h.Bits)
	var val big.Int
	for {
		digest := fn(h)
		val.SetBytes(digest[:])
		if val.Cmp(target) <= 0 {
			return
		}
		h.Nonce++
	}
}

// Check verifies h using the regtest sha256d PoW.
func Check(h *types.BlockHeader) error {
	return CheckWith(h, HashSHA256d)
}

// Solve increments h.Nonce until regtest sha256d Check(h) succeeds.
func Solve(h *types.BlockHeader) {
	SolveWith(h, HashSHA256d)
}
