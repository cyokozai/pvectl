package resource

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/verbose"
)

// liveReadTimeout bounds the reads from the nodes. A node can count as
// online while its API does not answer; get then shows the cluster rows
// instead of waiting through the SDK's retries.
const liveReadTimeout = 5 * time.Second

// ListedGuest is one guest of ListLiveGuests.
type ListedGuest struct {
	api.GuestSummary
	// Unlisted: the cluster list has no row for the guest, only its
	// node's own list does. Its create may not be finished, or it was
	// just deleted, so its config may not be readable.
	Unlisted bool
}

// ListLiveGuests returns the guests of guestType ("qemu" or "lxc") in
// the cluster list, brought up to date from each online node's own
// guest list. The cluster list lags a few seconds behind a create, start
// or stop (#141). It costs one call for the nodes plus one per online
// node, however many guests there are.
//
// A node that cannot be read leaves its guests as the cluster list has
// them: that must not take away the table.
func ListLiveGuests(ctx context.Context, c api.Client, guestType string) ([]ListedGuest, error) {
	all, err := c.ListGuests(ctx)
	if err != nil {
		return nil, err
	}
	var guests []ListedGuest
	index := map[int]int{} // vmid -> position in guests
	for _, g := range all {
		if g.Type == guestType {
			index[g.VMID] = len(guests)
			guests = append(guests, ListedGuest{GuestSummary: g})
		}
	}

	log := verbose.FromContext(ctx)
	liveCtx, cancel := context.WithTimeout(ctx, liveReadTimeout)
	defer cancel()
	nodes, err := c.ListNodes(liveCtx)
	if err != nil {
		log.Logf(verbose.LevelResolve, "nodes not read, showing the cluster list: %v", err)
	}
	live := make([][]api.GuestSummary, len(nodes))
	ForEach(liveCtx, len(nodes), 0, func(ctx context.Context, i int) {
		if nodes[i].Status != "online" {
			return
		}
		var err error
		if live[i], err = c.NodeGuests(ctx, nodes[i].Name, guestType); err != nil {
			log.Logf(verbose.LevelResolve, "guests of node %s not read, showing the cluster list: %v", nodes[i].Name, err)
		}
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, rows := range live {
		for _, g := range rows {
			if i, ok := index[g.VMID]; ok {
				guests[i].GuestSummary = withLive(guests[i].GuestSummary, g)
			} else {
				index[g.VMID] = len(guests)
				guests = append(guests, ListedGuest{GuestSummary: g, Unlisted: true})
			}
		}
	}
	return guests, nil
}

// WithConfig returns the objects whose config was read, for the outputs
// that print spec. objs[i] was built from guests[i], and configErr says
// why its config was not read, if it was not. An Unlisted guest without
// a config is left out with a warning (#155); any other fails the call,
// and so does every one when the command was canceled or has no Warn.
func WithConfig[T any](ctx context.Context, opts ReadOptions, kind string, guests []ListedGuest, objs []T, configErr func(T) error) ([]T, error) {
	var read []T
	var errs []error
	for i, g := range guests {
		err := configErr(objs[i])
		switch {
		case err == nil:
			read = append(read, objs[i])
		case g.Unlisted && opts.Warn != nil && ctx.Err() == nil:
			opts.Warn(fmt.Sprintf("%s %q (vmid %d, node %s) left out: only its node lists it, not the cluster, and its config was not read: %v",
				kind, g.Name, g.VMID, g.Node, err))
		default:
			errs = append(errs, fmt.Errorf("%s %q (vmid %d): config not read, so its spec cannot be printed: %w",
				kind, g.Name, g.VMID, err))
		}
	}
	return read, errors.Join(errs...)
}

// LiveGuest is ListLiveGuests for one guest already resolved: it reads
// the list of the guest's node only.
func LiveGuest(ctx context.Context, c api.Client, g api.GuestSummary) api.GuestSummary {
	liveCtx, cancel := context.WithTimeout(ctx, liveReadTimeout)
	defer cancel()
	rows, err := c.NodeGuests(liveCtx, g.Node, g.Type)
	if err != nil {
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "guests of node %s not read, showing the cluster list: %v", g.Node, err)
	}
	for _, live := range rows {
		if live.VMID == g.VMID {
			return withLive(g, live)
		}
	}
	return g
}

// withLive puts what the node's own list knows over a cluster row. Load
// counters, pool and HA state stay: only the cluster list has them all.
func withLive(g, live api.GuestSummary) api.GuestSummary {
	g.Name, g.Node, g.Status = live.Name, live.Node, live.Status
	g.MaxCPU, g.MaxMem, g.MaxDisk, g.Uptime = live.MaxCPU, live.MaxMem, live.MaxDisk, live.Uptime
	return g
}
