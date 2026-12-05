package api

import "sync"

// guestCache keeps the cluster list (GET /cluster/resources?type=vm)
// for the life of one client, which is one pvectl command (#95).
// Resolving several names, or applying several manifests, then reads
// the list once instead of once per name. Nothing is written to disk:
// the cache ends with the process.
//
// Any write drops it, so a command that creates, deletes, starts or
// moves a guest sees the result on its next read. Writes that go around
// this client (another user, the web UI) are not seen until the next
// command, which is the same window a single read always had.
//
// The zero value is empty and ready; a nil *guestCache never caches.
type guestCache struct {
	mu     sync.Mutex
	list   []GuestSummary
	filled bool
}

// get returns the cached list, calling read to fill it when empty. The
// lock is held across read so that concurrent callers share one request
// instead of racing to make their own. A failed read is not cached.
func (c *guestCache) get(read func() ([]GuestSummary, error)) ([]GuestSummary, error) {
	if c == nil {
		return read()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.filled {
		list, err := read()
		if err != nil {
			return nil, err
		}
		c.list, c.filled = list, true
	}
	return copyGuests(c.list), nil
}

// drop forgets the cached list.
func (c *guestCache) drop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list, c.filled = nil, false
}

// dropAfter wraps a write's completion callback so the cache is dropped
// once the write is over, whether it succeeded or not: a failed task
// may still have changed something.
func (c *guestCache) dropAfter(done func(error)) func(error) {
	return func(err error) {
		c.drop()
		done(err)
	}
}

// copyGuests hands each caller its own slice, so one caller changing a
// row (or its tags) cannot alter what the next caller reads.
func copyGuests(list []GuestSummary) []GuestSummary {
	out := make([]GuestSummary, len(list))
	for i, g := range list {
		g.Tags = append([]string(nil), g.Tags...)
		out[i] = g
	}
	return out
}
