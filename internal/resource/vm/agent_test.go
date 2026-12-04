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
