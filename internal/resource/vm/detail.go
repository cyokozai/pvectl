package vm

import (
	"context"

	"github.com/cyokozai/pvectl/internal/api"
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
		vm.network = &guestNetwork{err: reason}
		return
	}
	ifs, err := c.GuestInterfaces(ctx, summaryRef(&g))
	if err != nil {
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "vm %d: no addresses from the guest agent: %v", g.VMID, err)
	}
	vm.network = &guestNetwork{interfaces: ifs, err: err}
}
