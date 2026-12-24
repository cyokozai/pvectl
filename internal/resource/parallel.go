package resource

import (
	"context"
	"sync"
)

// DefaultConcurrency is how many per-guest reads run at once (#96).
// It is a constant, not a flag: Proxmox VE's pveproxy serves requests
// with a small pool of worker processes, and a CLI that opened dozens
// of connections at once would slow every other user of the cluster
// for a gain this command does not need.
const DefaultConcurrency = 8

// ForEach calls fn for every index in [0, n), at most limit at a time
// (DefaultConcurrency when limit <= 0), and returns when all are done.
// fn writes its result to slot i of a slice the caller owns, so the
// caller's order survives the parallelism. fn reports its own failures
// that way too: ForEach never stops early, because one guest that
// cannot be read should cost its own row, not the whole table.
//
// Only reads belong here. Writes stay sequential: Proxmox VE tasks lock
// guests and storage, and their order matters.
func ForEach(ctx context.Context, n, limit int, fn func(ctx context.Context, i int)) {
	if n <= 0 {
		return
	}
	if limit <= 0 {
		limit = DefaultConcurrency
	}
	if limit > n {
		limit = n
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i := range n {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			fn(ctx, i)
		}()
	}
	wg.Wait()
}
