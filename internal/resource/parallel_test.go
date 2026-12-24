package resource

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// Every index runs once, results land by index (so the caller keeps
// its order), and no more than limit run at the same time (#96).
func TestForEachBoundsConcurrencyAndKeepsOrder(t *testing.T) {
	const n, limit = 40, 4
	var running, peak atomic.Int32
	out := make([]int, n)

	ForEach(context.Background(), n, limit, func(_ context.Context, i int) {
		now := running.Add(1)
		for {
			old := peak.Load()
			if now <= old || peak.CompareAndSwap(old, now) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		out[i] = i * i
		running.Add(-1)
	})

	for i, v := range out {
		if v != i*i {
			t.Fatalf("out[%d] = %d, want %d", i, v, i*i)
		}
	}
	if p := peak.Load(); p > limit || p < 2 {
		t.Fatalf("peak concurrency = %d, want between 2 and %d", p, limit)
	}
}

func TestForEachDefaultsAndEmpty(t *testing.T) {
	ForEach(context.Background(), 0, 0, func(context.Context, int) { t.Fatal("called for n=0") })

	var calls atomic.Int32
	ForEach(context.Background(), 3, 0, func(context.Context, int) { calls.Add(1) })
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}
