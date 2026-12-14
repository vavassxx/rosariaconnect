package pow

import (
	"context"
	"encoding/hex"
	"errors"
	"testing"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/types"
)

func sampleHeader(netID uint32) types.BlockHeader {
	return types.BlockHeader{
		Version:      types.CurrentSchemaVersion,
		NetworkID:    netID,
		Height:       1,
		PreviousHash: types.Hash{1, 2, 3},
		MerkleRoot:   types.Hash{4, 5, 6},
		Timestamp:    1765650000,
		Bits:         RegtestBits,
		Nonce:        0,
	}
}

func TestPoWSolveCheckAndVector(t *testing.T) {
	h := sampleHeader(types.NetworkTestnet)

	// Verify deterministic Argon2id test vector.
	got := HashArgon2id(&h)
	const wantHex = "e3d969c53178d3d4143535b62cbf55d72a9b958cd824332ea90be77c82ec555b"
	if hex.EncodeToString(got[:]) != wantHex {
		t.Fatalf("argon2id vector mismatch: got %x, want %s", got, wantHex)
	}

	// Domain separation by network_id must change PoW digest.
	hReg := sampleHeader(types.NetworkRegtest)
	if HashArgon2id(&hReg) == got {
		t.Fatalf("expected different Argon2id digest for different network_id")
	}

	// Solve and verify with Argon2id.
	SolveWith(&h, HashArgon2id)
	if err := CheckWith(&h, HashArgon2id); err != nil {
		t.Fatalf("CheckWith(HashArgon2id) failed after SolveWith: %v", err)
	}

	// Impossible target (bits = 0) must fail.
	hBad := h
	hBad.Bits = 0
	if err := CheckWith(&hBad, HashArgon2id); !errors.Is(err, ErrInvalidPoW) {
		t.Fatalf("expected ErrInvalidPoW for zero target, got %v", err)
	}

	// TargetToCompact round-trip and BlockWork sanity.
	rt := TargetToCompact(CompactToTarget(RegtestBits))
	if rt != RegtestBits {
		t.Fatalf("TargetToCompact round-trip: got 0x%08x, want 0x%08x", rt, RegtestBits)
	}
	wEasy, err := BlockWork(RegtestBits)
	if err != nil || wEasy.Sign() <= 0 {
		t.Fatalf("BlockWork(RegtestBits): %v", err)
	}
	wHard, err := BlockWork(0x1d00ffff)
	if err != nil || wHard.Cmp(wEasy) <= 0 {
		t.Fatalf("expected harder target to produce greater work")
	}
}

func TestWorkerSolveContextAndCancel(t *testing.T) {
	h := sampleHeader(types.NetworkRegtest)
	if err := SolveContext(t.Context(), &h, HashSHA256d, WorkerConfig{Threads: 2}); err != nil {
		t.Fatalf("SolveContext failed: %v", err)
	}
	if err := CheckWith(&h, HashSHA256d); err != nil {
		t.Fatalf("CheckWith after SolveContext failed: %v", err)
	}

	// Cancellation on an impossible/hard target must stop immediately.
	hard := sampleHeader(types.NetworkRegtest)
	hard.Bits = 0x1700ffff
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := SolveContext(ctx, &hard, HashSHA256d, WorkerConfig{Threads: 1, ThrottlePause: 5 * time.Millisecond}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
}

func BenchmarkSHA256d(b *testing.B) {
	h := sampleHeader(types.NetworkRegtest)
	b.ResetTimer()
	for b.Loop() {
		_ = HashSHA256d(&h)
		h.Nonce++
	}
}

func BenchmarkArgon2id_8MiB(b *testing.B) {
	h := sampleHeader(types.NetworkTestnet)
	b.ResetTimer()
	for b.Loop() {
		_ = HashArgon2idParams(&h, 1, 8*1024, 1)
		h.Nonce++
	}
}

func BenchmarkArgon2id_16MiB(b *testing.B) {
	h := sampleHeader(types.NetworkTestnet)
	b.ResetTimer()
	for b.Loop() {
		_ = HashArgon2idParams(&h, 1, 16*1024, 1)
		h.Nonce++
	}
}

func BenchmarkArgon2id_32MiB(b *testing.B) {
	h := sampleHeader(types.NetworkTestnet)
	b.ResetTimer()
	for b.Loop() {
		_ = HashArgon2idParams(&h, 1, 32*1024, 1)
		h.Nonce++
	}
}

func BenchmarkArgon2id_64MiB(b *testing.B) {
	h := sampleHeader(types.NetworkTestnet)
	b.ResetTimer()
	for b.Loop() {
		_ = HashArgon2idParams(&h, 1, 64*1024, 1)
		h.Nonce++
	}
}

func BenchmarkScrypt_16MiB(b *testing.B) {
	h := sampleHeader(types.NetworkTestnet)
	b.ResetTimer()
	for b.Loop() {
		if _, err := HashScryptParams(&h, 16384, 8, 1); err != nil {
			b.Fatal(err)
		}
		h.Nonce++
	}
}

func BenchmarkScrypt_32MiB(b *testing.B) {
	h := sampleHeader(types.NetworkTestnet)
	b.ResetTimer()
	for b.Loop() {
		if _, err := HashScryptParams(&h, 32768, 8, 1); err != nil {
			b.Fatal(err)
		}
		h.Nonce++
	}
}
