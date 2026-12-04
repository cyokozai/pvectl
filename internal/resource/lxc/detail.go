package lxc

import (
	"context"
	"fmt"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/verbose"
)

// guestNetwork is a container's network as /interfaces reports it, or
// the reason it could not be read.
type guestNetwork struct {
	interfaces []api.GuestInterface
	err        error
}

// readDetail builds the full object for one cluster row: the config
// read, then the interfaces read while the container runs. A failed
// config read costs the row, not the command (#96).
func readDetail(ctx context.Context, c api.Client, g api.GuestSummary) *LinuxContainer {
	cfg, err := c.LxcConfig(ctx, refOf(&g))
	if err != nil {
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "container %d: config not read: %v", g.VMID, err)
		ct := newLinuxContainerFromSummary(g)
		ct.configErr = err
		return ct
	}
	ct := newLinuxContainerFromConfig(g, cfg)
	ct.readNetwork(ctx, c, g)
	return ct
}

// readNetwork reads the container's interfaces. A stopped container
// has none, so it is not asked. No agent is involved (ADR-010).
func (ct *LinuxContainer) readNetwork(ctx context.Context, c api.Client, g api.GuestSummary) {
	if g.Status != "running" {
		ct.network = &guestNetwork{err: fmt.Errorf("%w (status %s)", api.ErrGuestNotRunning, g.Status)}
		return
	}
	ifs, err := c.GuestInterfaces(ctx, refOf(&g))
	if err != nil {
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "container %d: interfaces not read: %v", g.VMID, err)
	}
	ct.network = &guestNetwork{interfaces: ifs, err: err}
}
