package e2e

import (
	"fmt"
	"testing"
)

// descriptionBlock is a description written with YAML's "|", which
// keeps a trailing newline. Proxmox VE strips trailing whitespace from
// the description when it writes the guest config (qemu-server and
// pve-container both run s/\s+$// on it), so the live value has none.
const descriptionBlock = "  description: |\n    first line\n    second line\n"

// TestDescriptionWithTrailingNewlineDiffsClean is issue #104: after
// applying a "|" description, diff must exit 0 even though Proxmox VE
// stored the value without the trailing newline.
func TestDescriptionWithTrailingNewlineDiffsClean(t *testing.T) {
	cases := []struct {
		kind, manifest string
		vmid           int
		seed           bool
	}{
		{"vm", fmt.Sprintf(manifestTemplate, 2, 1024), 200, false},
		{"ct", ctManifest, 300, true},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			e := newEnv(t)
			if tc.seed {
				seedTemplate(e)
			}
			path := writeFile(t, "guest.yaml", tc.manifest+descriptionBlock)

			if _, stderr, err := e.run(t, "apply", "-f", path); err != nil {
				t.Fatalf("apply: %v\nstderr: %s", err, stderr)
			}
			if got := e.server.Guest(tc.vmid).Config["description"]; got != "first line\nsecond line" {
				t.Fatalf("stored description = %q, want the trailing newline stripped as Proxmox VE does", got)
			}
			if stdout, stderr, err := e.run(t, "diff", "-f", path); err != nil {
				t.Fatalf("diff: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
			}
		})
	}
}
