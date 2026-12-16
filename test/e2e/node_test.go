package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

func seedNodes(e *env) {
	e.server.PutNode(pvefake.Node{
		Name: "pve1", Status: "online", CPU: 0.125, MaxCPU: 8, Mem: 3 << 30, MaxMem: 32 << 30, Uptime: 90061,
		Bridges: []pvefake.Bridge{
			{Name: "vmbr0", Type: "bridge", CIDR: "192.0.2.5/24", Active: true},
			{Name: "vmbr1", Type: "bridge", Active: true},
		},
	})
	e.server.PutNode(pvefake.Node{Name: "pve2", Status: "offline"})
	e.server.PutNode(pvefake.Node{
		Name: "pve3", Status: "online", CPU: 0.02, MaxCPU: 4, Mem: 1 << 30, MaxMem: 8 << 30, Uptime: 3600,
		NetworkDenied: true,
	})
}

// #73: the nodes a manifest's spec.targetNode can name, and the bridges
// its networks[].bridge can name, through the real command stack.
func TestGetNodeRoundTrip(t *testing.T) {
	e := newEnv(t)
	seedNodes(e)

	stdout, stderr, err := e.run(t, "get", "nodes")
	if err != nil {
		t.Fatalf("get nodes: %v\nstderr: %s", err, stderr)
	}
	t.Logf("get nodes:\n%s", stdout)
	rows := tableCells(t, stdout)
	if got := rows["pve1"]; got["STATUS"] != "online" || got["CORES"] != "8" || got["CPU%"] != "12%" || got["MEMORY"] != "3.0Gi/32.0Gi" || got["UPTIME"] != "1d1h" {
		t.Errorf("pve1 row = %v", got)
	}
	if rows["pve2"]["STATUS"] != "offline" {
		t.Errorf("pve2 row = %v", rows["pve2"])
	}
	for _, req := range e.server.Requests() {
		if strings.Contains(req, "/network") {
			t.Errorf("the default table read %s; only -o wide pays for bridges", req)
		}
	}

	stdout, stderr, err = e.run(t, "get", "node", "-o", "wide")
	if err != nil {
		t.Fatalf("get node -o wide: %v\nstderr: %s", err, stderr)
	}
	t.Logf("get node -o wide:\n%s", stdout)
	rows = tableCells(t, stdout)
	want := map[string]string{"pve1": "vmbr0,vmbr1", "pve2": "<offline>", "pve3": "<forbidden>"}
	for name, cell := range want {
		if rows[name]["BRIDGES"] != cell {
			t.Errorf("BRIDGES of %s = %q, want %q", name, rows[name]["BRIDGES"], cell)
		}
	}
	if e.server.SawRequest("GET", "/api2/json/nodes/pve2/network") {
		t.Error("an offline node was asked for its network")
	}

	stdout, stderr, err = e.run(t, "get", "no", "pve1", "-o", "yaml")
	if err != nil {
		t.Fatalf("get no pve1 -o yaml: %v\nstderr: %s", err, stderr)
	}
	for _, s := range []string{"kind: Node", "name: pve1", "state: online", "name: vmbr0", "cidr: 192.0.2.5/24"} {
		if !strings.Contains(stdout, s) {
			t.Errorf("yaml lacks %q:\n%s", s, stdout)
		}
	}
	if strings.Contains(stdout, "spec:") {
		t.Errorf("yaml carries a spec:\n%s", stdout)
	}

	stdout, stderr, err = e.run(t, "describe", "node", "pve1")
	if err != nil {
		t.Fatalf("describe node: %v\nstderr: %s", err, stderr)
	}
	for _, s := range []string{"Status:", "online", "vmbr0:", "192.0.2.5/24"} {
		if !strings.Contains(stdout, s) {
			t.Errorf("describe lacks %q:\n%s", s, stdout)
		}
	}

	// What get -o yaml printed does not apply: the kind is read-only.
	path := filepath.Join(t.TempDir(), "node.yaml")
	out, _, _ := e.run(t, "get", "node", "pve1", "-o", "yaml")
	if err := os.WriteFile(path, []byte(out), 0600); err != nil {
		t.Fatal(err)
	}
	_, stderr, err = e.run(t, "apply", "-f", path)
	if err == nil || !strings.Contains(stderr, "kind Node is read-only") {
		t.Errorf("apply of a node: err = %v, stderr = %q", err, stderr)
	}
}
