package e2e

import (
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

const e2eTemplate = "local:vztmpl/debian-12-standard_12.7-1_amd64.tar.zst"

func seedStorage(e *env) {
	e.server.PutNode(pvefake.Node{
		Name: "pve1", Status: "online",
		Storages: []pvefake.Storage{
			{Name: "local", Type: "dir", Content: "iso,vztmpl,backup", Used: 10 << 30, Total: 100 << 30, Avail: 90 << 30},
			{Name: "local-lvm", Type: "lvmthin", Content: "images,rootdir", Used: 1 << 30, Total: 50 << 30, Avail: 49 << 30},
		},
	})
	e.server.PutNode(pvefake.Node{
		Name: "pve2", Status: "online",
		Storages: []pvefake.Storage{
			{Name: "local", Type: "dir", Content: "iso,vztmpl", Used: 5 << 30, Total: 100 << 30, Avail: 95 << 30},
		},
	})
	e.server.PutNode(pvefake.Node{Name: "pve3", Status: "online", StorageDenied: true})
	e.server.AddVolume("pve1", "local", pvefake.Volume{VolID: e2eTemplate, Content: "vztmpl", Format: "tzst", Size: 126 << 20})
	e.server.AddVolume("pve1", "local", pvefake.Volume{VolID: "local:iso/debian-12.iso", Content: "iso", Format: "iso", Size: 600 << 20})
	e.server.AddVolume("pve1", "local", pvefake.Volume{VolID: "local:backup/vzdump-lxc-200.tar.zst", Content: "backup", Format: "tzst"})
}

// The storages a manifest's rootfs.storage can name, and the templates
// its osTemplate.volid can name, through the real command stack.
func TestGetStorageRoundTrip(t *testing.T) {
	e := newEnv(t)
	seedStorage(e)

	stdout, stderr, err := e.run(t, "get", "storage")
	if err != nil {
		t.Fatalf("get storage: %v\nstderr: %s", err, stderr)
	}
	t.Logf("get storage:\n%s", stdout)
	if !strings.Contains(stdout, "<forbidden>") || !strings.Contains(stdout, "pve3") {
		t.Errorf("the node that refused the read has no row:\n%s", stdout)
	}
	for _, req := range e.server.Requests() {
		if strings.HasSuffix(req, "/content") {
			t.Errorf("the default table read %s; only -o wide, yaml and json pay for content", req)
		}
	}

	stdout, stderr, err = e.run(t, "get", "sto", "local")
	if err != nil {
		t.Fatalf("get sto local: %v\nstderr: %s", err, stderr)
	}
	t.Logf("get sto local:\n%s", stdout)
	var nodes []string
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n")[1:] {
		f := strings.Fields(line)
		if f[0] == "local" {
			nodes = append(nodes, f[1])
		}
	}
	if strings.Join(nodes, ",") != "pve1,pve2" {
		t.Errorf("get sto local showed local on %v, want pve1,pve2:\n%s", nodes, stdout)
	}

	stdout, stderr, err = e.run(t, "get", "storages", "-o", "wide")
	if err != nil {
		t.Fatalf("get storages -o wide: %v\nstderr: %s", err, stderr)
	}
	t.Logf("get storages -o wide:\n%s", stdout)

	stdout, stderr, err = e.run(t, "describe", "storage", "local")
	if err != nil {
		t.Fatalf("describe storage local: %v\nstderr: %s", err, stderr)
	}
	t.Logf("describe storage local:\n%s", stdout)
	for _, s := range []string{"Node:", "pve1", "pve2", e2eTemplate, "local:iso/debian-12.iso", "pve3", "not read"} {
		if !strings.Contains(stdout, s) {
			t.Errorf("describe lacks %q:\n%s", s, stdout)
		}
	}

	// yaml cannot carry pve3's placeholder row, so it says why it fails.
	_, _, err = e.run(t, "get", "storage", "local", "-o", "yaml")
	if err == nil || !strings.Contains(err.Error(), "pve3") || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("get storage -o yaml with a refusing node: err = %v", err)
	}
	e.server.PutNode(pvefake.Node{Name: "pve3", Status: "offline"})
	stdout, stderr, err = e.run(t, "get", "storage", "local", "-o", "yaml")
	if err != nil {
		t.Fatalf("get storage local -o yaml: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(stdout, "volid: "+e2eTemplate) || strings.Contains(stdout, "vzdump") {
		t.Errorf("yaml volumes wrong:\n%s", stdout)
	}
}
