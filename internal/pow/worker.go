package pow

import (
	"context"
	"math/big"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/types"
)

// WorkerConfig bounds CPU and thermal/battery usage for mining workers.
type WorkerConfig struct {
	Threads       int           // 0 defaults to 1 (explicit conservative default)
	ThrottlePause time.Duration // optional pause between hash attempts to limit heat/battery
}

// SolveContext searches for a valid Nonce across cfg.Threads workers until found or ctx is cancelled.
func SolveContext(ctx context.Context, h *types.BlockHeader, fn HashFunc, cfg WorkerConfig) error {
	if fn == nil {
		fn = HashSHA256d
	}
	threads := cfg.Threads
	if threads <= 0 {
		threads = 1
	}
	if maxCPU := runtime.NumCPU(); threads > maxCPU {
		threads = maxCPU
	}

	target := CompactToTarget(h.Bits)
	if target.Sign() <= 0 {
		return ErrInvalidPoW
	}

	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var found atomic.Bool
	var winnerNonce atomic.Uint64
	var wg sync.WaitGroup

	baseNonce := h.Nonce
	for t := 0; t < threads; t++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			local := *h
			local.Nonce = baseNonce + uint64(workerID)
			var val big.Int

			for !found.Load() {
				if subCtx.Err() != nil {
					return
				}
				digest := fn(&local)
				val.SetBytes(digest[:])
				if val.Cmp(target) <= 0 {
					if found.CompareAndSwap(false, true) {
						winnerNonce.Store(local.Nonce)
						cancel()
					}
					return
				}
				local.Nonce += uint64(threads)
				if cfg.ThrottlePause > 0 {
					select {
					case <-subCtx.Done():
						return
					case <-time.After(cfg.ThrottlePause):
					}
				}
			}
		}(t)
	}

	wg.Wait()
	if found.Load() {
		h.Nonce = winnerNonce.Load()
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrInvalidPoW
}
