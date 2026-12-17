package e2e

import (
	"fmt"
	"strings"
	"testing"
)

// TestRunStrategyReadsLivePowerState reproduces #109 through the real
// stack: right after a stop (or start) /cluster/resources still reports
// the old power state, because pvestatd refreshes it only every few
// seconds. apply must judge runStrategy from status/current instead of
// answering "unchanged" and leaving the guest in the wrong state.
func TestRunStrategyReadsLivePowerState(t *testing.T) {
	vmDoc := func(strategy string) string {
		return fmt.Sprintf(manifestTemplate, 2, 1024) + "  runStrategy: " + strategy + "\n"
	}
	ctDoc := func(strategy string) string {
		return ctManifest + "  runStrategy: " + strategy + "\n"
	}
	cases := []struct {
		kind, ref string
		vmid      int
		doc       func(string) string
	}{
		{"qemu", "virtualmachine/e2e-vm", 200, vmDoc},
		{"lxc", "linuxcontainer/e2e-ct", 300, ctDoc},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			e := newEnv(t)
			seedTemplate(e)
			apply := func(strategy string) string {
				t.Helper()
				stdout, stderr, err := e.run(t, "apply", "-f", writeFile(t, "m.yaml", tc.doc(strategy)))
				if err != nil {
					t.Fatalf("apply(%s): %v\nstderr: %s", strategy, err, stderr)
				}
				return stdout
			}

			apply("Halted")
			if g := e.server.Guest(tc.vmid); g == nil || g.Status != "stopped" {
				t.Fatalf("guest after Halted = %+v, want stopped", g)
			}

			// The cluster row has not caught up with the stop yet.
			e.server.SetClusterStatus(tc.vmid, "running")
			if out := apply("Always"); !strings.Contains(out, tc.ref+" configured") {
				t.Errorf("apply(Always) stdout = %q, want configured", out)
			}
			if g := e.server.Guest(tc.vmid); g.Status != "running" {
				t.Fatalf("guest after Always = %+v, want running", g)
			}

			// And the other way round: the start has not reached it yet.
			e.server.SetClusterStatus(tc.vmid, "stopped")
			if out := apply("Halted"); !strings.Contains(out, tc.ref+" configured") {
				t.Errorf("apply(Halted) stdout = %q, want configured", out)
			}
			if g := e.server.Guest(tc.vmid); g.Status != "stopped" {
				t.Fatalf("guest after Halted = %+v, want stopped", g)
			}
		})
	}
}
