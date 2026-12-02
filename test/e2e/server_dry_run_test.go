package e2e

import (
	"strings"
	"testing"
)

const dryRunCloneManifest = `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: dry-clone
spec:
  targetNode: %NODE%
  vmid: 310
  clone: %SOURCE%
`

func dryRunClone(node, source string) string {
	return strings.NewReplacer("%NODE%", node, "%SOURCE%", source).Replace(dryRunCloneManifest)
}

// TestServerDryRunCreateChecksTheCluster covers #69 through the real
// client: the create's server dry-run reads /nodes and the clone source,
// fails where the real apply would, and writes nothing either way.
func TestServerDryRunCreateChecksTheCluster(t *testing.T) {
	for _, tc := range []struct {
		name, node, source string
		wantErr            string
	}{
		{"unknown node", "pve9", "template-ubuntu", `spec.targetNode "pve9" is not a node of this cluster`},
		{"unknown clone source", "pve1", "no-such-template", `clone source "no-such-template"`},
		{"existing node and source", "pve1", "template-ubuntu", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			e.server.AddNode("pve1", "online")
			e.server.AddNode("pve2", "online")
			path := writeYAML(t, "dry.yaml", dryRunClone(tc.node, tc.source))

			stdout, stderr, err := e.run(t, "apply", "-f", path, "--dry-run=server", "-v=3")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(stderr, tc.wantErr) {
					t.Fatalf("apply error = %v, stderr = %q, want %q", err, stderr, tc.wantErr)
				}
				if strings.Contains(stdout, "created") {
					t.Errorf("stdout = %q, want no created line", stdout)
				}
			} else {
				if err != nil {
					t.Fatalf("apply --dry-run=server: %v\nstderr: %s", err, stderr)
				}
				if !strings.Contains(stdout, "virtualmachine/dry-clone created (server dry run)") {
					t.Errorf("stdout = %q", stdout)
				}
				for _, want := range []string{`node "pve1" exists`, `clone source "template-ubuntu" is vmid 100`, "vmid 310 is not used"} {
					if !strings.Contains(stderr, want) {
						t.Errorf("-v=3 log missing %q:\n%s", want, stderr)
					}
				}
			}
			if !e.server.SawRequest("GET", "/api2/json/nodes") {
				t.Errorf("the node list was not read: %v", e.server.Requests())
			}
			for _, r := range e.server.Requests() {
				if strings.HasPrefix(r, "POST") || strings.HasPrefix(r, "PUT") || strings.HasPrefix(r, "DELETE") {
					t.Errorf("server dry run wrote: %s", r)
				}
			}
		})
	}
}
