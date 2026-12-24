package lxc

import (
	"context"
	"fmt"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/resource/guestnet"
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
		ct.Status.ConfigError = err.Error()
		return ct
	}
	ct := newLinuxContainerFromConfig(g, cfg)
	ct.readNetwork(ctx, c, g, cfg)
	return ct
}

// readNetwork reads the container's interfaces. A stopped container
// has none, so it is not asked. No agent is involved (ADR-010).
func (ct *LinuxContainer) readNetwork(ctx context.Context, c api.Client, g api.GuestSummary, cfg map[string]any) {
	if g.Status != "running" {
		ct.setNetwork(&guestNetwork{err: fmt.Errorf("%w (status %s)", api.ErrGuestNotRunning, g.Status)}, cfg, g.Status)
		return
	}
	ifs, err := c.GuestInterfaces(ctx, refOf(&g))
	if err != nil {
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "container %d: interfaces not read: %v", g.VMID, err)
	}
	ct.setNetwork(&guestNetwork{interfaces: ifs, err: err}, cfg, g.Status)
}

// setNetwork records the read and fills status from it. When the read
// failed for a running container, its static netN addresses stand in,
// marked as coming from the config.
func (ct *LinuxContainer) setNetwork(n *guestNetwork, cfg map[string]any, state string) {
	ct.network = n
	st := ct.Status
	st.Interfaces = guestnet.Interfaces(n.interfaces)
	if n.err != nil {
		st.IPAddressesError = n.err.Error()
	}
	if addrs := guestnet.Addresses(n.interfaces); len(addrs) > 0 {
		st.IPAddresses, st.IPAddressesFrom = addrs, guestnet.FromGuest
		return
	}
	if n.err != nil && state == "running" {
		if addrs := staticAddresses(cfg); len(addrs) > 0 {
			st.IPAddresses, st.IPAddressesFrom = addrs, guestnet.FromConfig
		}
	}
}
