package vm

import (
	"fmt"
	"strings"

	"github.com/cyokozai/pvectl/internal/api"
)

// agentSkipReason reports why a VM's guest agent need not be asked:
// the VM is not running, or its config does not enable the agent.
// Proxmox VE would refuse both anyway, but only after a request, so
// reading the config first saves one call per such VM (#98). Nil means
// the agent is worth asking.
func agentSkipReason(state string, cfg map[string]any) error {
	if state != "running" {
		return fmt.Errorf("%w (status %s)", api.ErrGuestNotRunning, state)
	}
	if !agentEnabled(cfg["agent"]) {
		return fmt.Errorf("%w: agent is not enabled in the VM config", api.ErrGuestAgentNotConfigured)
	}
	return nil
}

// agentEnabled reads the qemu "agent" config value: a plain 1, or a
// property string whose first item, or enabled=, is 1.
func agentEnabled(v any) bool {
	value := fmt.Sprintf("%v", v)
	for i, part := range strings.Split(value, ",") {
		if (i == 0 && part == "1") || part == "enabled=1" {
			return true
		}
	}
	return false
}
