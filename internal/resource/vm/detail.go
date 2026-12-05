package vm

import (
	"context"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/resource/guestnet"
	"github.com/cyokozai/pvectl/internal/verbose"
)

// guestNetwork is a VM's network as the guest agent reports it, or the
// reason it could not be read.
type guestNetwork struct {
	interfaces []api.GuestInterface
	err        error
}

// readDetail builds the full object for one cluster row: the config
// read, then the network read when the agent can answer. A failed
// config read does not fail the command: the row falls back to what
// the cluster list carries and remembers why (#96).
func readDetail(ctx context.Context, c api.Client, g api.GuestSummary) *VM {
	cfg, err := c.QemuConfig(ctx, summaryRef(&g))
	if err != nil {
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "vm %d: config not read: %v", g.VMID, err)
		vm := newVMFromSummary(g)
		vm.configErr = err
		vm.Status.ConfigError = err.Error()
		return vm
	}
	vm := newVMFromConfig(g, cfg)
	vm.readNetwork(ctx, c, g, cfg)
	return vm
}

// readNetwork asks the guest agent for the VM's interfaces, unless the
// config and power state already say it cannot answer (#98).
func (vm *VM) readNetwork(ctx context.Context, c api.Client, g api.GuestSummary, cfg map[string]any) {
	if reason := agentSkipReason(g.Status, cfg); reason != nil {
		vm.setNetwork(&guestNetwork{err: reason}, cfg, g.Status)
		return
	}
	ifs, err := c.GuestInterfaces(ctx, summaryRef(&g))
	if err != nil {
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "vm %d: no addresses from the guest agent: %v", g.VMID, err)
	}
	vm.setNetwork(&guestNetwork{interfaces: ifs, err: err}, cfg, g.Status)
}

// setNetwork records the read and fills status from it. The addresses
// come from the agent; when it gave none and the VM runs, the static
// ipconfigN addresses stand in, marked as coming from the config
// (ADR-009 §4). A stopped VM gets none: what it would use is a guess.
func (vm *VM) setNetwork(n *guestNetwork, cfg map[string]any, state string) {
	vm.network = n
	st := vm.Status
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
