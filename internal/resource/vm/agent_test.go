package vm

import (
	"errors"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
)

// The config and the power state already say when the agent cannot
// answer, so those VMs are never asked (#98).
func TestAgentSkipReason(t *testing.T) {
	cases := []struct {
		name  string
		state string
		cfg   map[string]any
		want  error
	}{
		{"running with agent", "running", map[string]any{"agent": "1"}, nil},
		{"agent as property string", "running", map[string]any{"agent": "enabled=1,fstrim_cloned_disks=1"}, nil},
		{"agent first item", "running", map[string]any{"agent": "1,type=virtio"}, nil},
		{"agent number", "running", map[string]any{"agent": float64(1)}, nil},
		{"stopped", "stopped", map[string]any{"agent": "1"}, api.ErrGuestNotRunning},
		{"paused", "paused", map[string]any{"agent": "1"}, api.ErrGuestNotRunning},
		{"no agent key", "running", map[string]any{}, api.ErrGuestAgentNotConfigured},
		{"agent off", "running", map[string]any{"agent": "0"}, api.ErrGuestAgentNotConfigured},
		{"agent disabled", "running", map[string]any{"agent": "enabled=0"}, api.ErrGuestAgentNotConfigured},
		// The qemu "agent" property is "[enabled=]<boolean>[,...]", and
		// a Proxmox boolean is 1|on|yes|true or 0|off|no|false, in any
		// case (PVE::JSONSchema). enabled defaults to 0.
		{"on", "running", map[string]any{"agent": "on"}, nil},
		{"yes", "running", map[string]any{"agent": "yes"}, nil},
		{"true", "running", map[string]any{"agent": "true"}, nil},
		{"TRUE upper case", "running", map[string]any{"agent": "TRUE"}, nil},
		{"enabled=on", "running", map[string]any{"agent": "enabled=on,type=virtio"}, nil},
		{"enabled=yes", "running", map[string]any{"agent": "type=isa,enabled=yes"}, nil},
		{"enabled=true", "running", map[string]any{"agent": "enabled=true"}, nil},
		{"off", "running", map[string]any{"agent": "off"}, api.ErrGuestAgentNotConfigured},
		{"no", "running", map[string]any{"agent": "no"}, api.ErrGuestAgentNotConfigured},
		{"false", "running", map[string]any{"agent": "false,fstrim_cloned_disks=1"}, api.ErrGuestAgentNotConfigured},
		{"enabled=off", "running", map[string]any{"agent": "enabled=off"}, api.ErrGuestAgentNotConfigured},
		{"options only", "running", map[string]any{"agent": "type=virtio"}, api.ErrGuestAgentNotConfigured},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := agentSkipReason(tc.state, tc.cfg)
			if !errors.Is(got, tc.want) || (tc.want == nil && got != nil) {
				t.Fatalf("agentSkipReason() = %v, want %v", got, tc.want)
			}
		})
	}
}
