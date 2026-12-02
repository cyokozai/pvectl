package e2e

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/cmd"
	"github.com/cyokozai/pvectl/test/pvefake"
)

// partialManifest manages only the disk of an existing VM; cores and
// memory are not written, so they do not exist for it (ADR-005, #71).
const partialManifest = `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: running-vm
spec:
  targetNode: pve1
  disks:
    - name: scsi0
      size: 64G
      storage: local-lvm
`

func seedRunningVM(e *env) {
	e.server.AddGuest(pvefake.Guest{
		VMID: 150, Name: "running-vm", Node: "pve1", Status: "running",
		Config: map[string]any{
			"name": "running-vm", "cores": "4", "memory": "8192",
			"scsi0": "local-lvm:vm-150-disk-0,size=32G",
		},
	})
}

func writeYAML(t *testing.T, name, doc string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestPartialUpdateManifest proves an update manifest that writes only
// targetNode and disks passes diff and apply, grows the disk, and leaves
// the unwritten sizing alone.
func TestPartialUpdateManifest(t *testing.T) {
	e := newEnv(t)
	seedRunningVM(e)
	path := writeYAML(t, "partial.yaml", partialManifest)

	stdout, stderr, err := e.run(t, "diff", "-f", path)
	var exitErr *cmd.ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("diff error = %v, want exit code 1 (a difference)\nstderr: %s", err, stderr)
	}
	if strings.Contains(stdout, "cores") || strings.Contains(stdout, "memory") {
		t.Errorf("diff shows unwritten sizing:\n%s", stdout)
	}

	stdout, stderr, err = e.run(t, "apply", "-f", path)
	if err != nil {
		t.Fatalf("apply: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(stdout, "virtualmachine/running-vm configured") {
		t.Fatalf("stdout = %q", stdout)
	}
	g := e.server.Guest(150)
	if g.Config["cores"] != "4" || g.Config["memory"] != "8192" {
		t.Errorf("sizing changed: %+v", g.Config)
	}
	if disk, _ := g.Config["scsi0"].(string); !strings.Contains(disk, "size=64G") {
		t.Errorf("scsi0 = %v, want grown to 64G", g.Config["scsi0"])
	}
}

// TestDirectCreateWithoutSizingFails keeps the direct-create rule: a VM
// that does not exist and is not cloned needs cores and memory.
func TestDirectCreateWithoutSizingFails(t *testing.T) {
	e := newEnv(t)
	doc := strings.Replace(partialManifest, "running-vm", "fresh-vm", 1)
	_, stderr, err := e.run(t, "apply", "-f", writeYAML(t, "fresh.yaml", doc))
	if err == nil || !strings.Contains(stderr, "spec.resources.cpu.cores") {
		t.Fatalf("apply error = %v, stderr = %q, want the cores requirement", err, stderr)
	}
	if e.server.SawRequest("POST", "/api2/json/nodes/pve1/qemu") {
		t.Error("a VM was created")
	}
}
