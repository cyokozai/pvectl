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

// agentEnabled reads the qemu "agent" property, "[enabled=]<boolean>
// [,fstrim_cloned_disks=...][,type=...]". enabled is the default key,
// so a first item without "=" is its value; it defaults to off.
func agentEnabled(v any) bool {
	for i, part := range strings.Split(fmt.Sprintf("%v", v), ",") {
		key, value, ok := strings.Cut(part, "=")
		switch {
		case !ok && i == 0:
			return pveTrue(key)
		case ok && key == "enabled":
			return pveTrue(value)
		}
	}
	return false
}

// pveTrue reads a Proxmox VE boolean: 1, on, yes or true, in any case
// (PVE::JSONSchema accepts those, and 0/off/no/false for false).
func pveTrue(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "on", "yes", "true":
		return true
	}
	return false
}
