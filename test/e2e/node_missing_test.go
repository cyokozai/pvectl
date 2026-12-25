package e2e

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// #142: without Sys.Audit, GET /nodes answers only the name and status.
// What it did not answer shows as "-" and is left out of yaml and json;
// a value that really is 0 stays 0.
func TestGetNodeValuesNotReturned(t *testing.T) {
	e := newEnv(t)
	e.server.PutNode(pvefake.Node{Name: "denied", Status: "online", LoadDenied: true})
	e.server.PutNode(pvefake.Node{Name: "idle", Status: "online", CPU: 0, MaxCPU: 4, Mem: 0, MaxMem: 8 << 30, Uptime: 59})

	for _, args := range [][]string{{"get", "node"}, {"get", "node", "-o", "wide"}} {
		stdout, stderr, err := e.run(t, args...)
		if err != nil {
			t.Fatalf("%v: %v\nstderr: %s", args, err, stderr)
		}
		t.Logf("%v:\n%s", args, stdout)
		rows := tableCells(t, stdout)
		for col, want := range map[string][2]string{
			"STATUS": {"online", "online"},
			"CORES":  {"-", "4"},
			"CPU%":   {"-", "0%"},
			"MEMORY": {"-", "0/8.0Gi"},
			"UPTIME": {"-", "59s"},
		} {
			if got := rows["denied"][col]; got != want[0] {
				t.Errorf("%v: %s of denied = %q, want %q", args, col, got, want[0])
			}
			if got := rows["idle"][col]; got != want[1] {
				t.Errorf("%v: %s of idle = %q, want %q", args, col, got, want[1])
			}
		}
	}

	keys := []string{"uptime", "cpu", "cores", "memoryUsedBytes", "maxMemBytes"}
	for name, returned := range map[string]bool{"denied": false, "idle": true} {
		stdout, stderr, err := e.run(t, "get", "node", name, "-o", "json")
		if err != nil {
			t.Fatalf("get node %s -o json: %v\nstderr: %s", name, err, stderr)
		}
		t.Logf("get node %s -o json:\n%s", name, stdout)
		var doc struct {
			Status map[string]any `json:"status"`
		}
		if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
			t.Fatalf("json: %v\n%s", err, stdout)
		}
		for _, k := range keys {
			if _, ok := doc.Status[k]; ok != returned {
				t.Errorf("json of %s: has %q = %v, want %v", name, k, ok, returned)
			}
		}

		stdout, stderr, err = e.run(t, "get", "node", name, "-o", "yaml")
		if err != nil {
			t.Fatalf("get node %s -o yaml: %v\nstderr: %s", name, err, stderr)
		}
		t.Logf("get node %s -o yaml:\n%s", name, stdout)
		for _, k := range keys {
			if ok := strings.Contains(stdout, " "+k+":"); ok != returned {
				t.Errorf("yaml of %s: has %q = %v, want %v", name, k, ok, returned)
			}
		}
	}

	stdout, stderr, err := e.run(t, "describe", "node", "denied")
	if err != nil {
		t.Fatalf("describe node: %v\nstderr: %s", err, stderr)
	}
	t.Logf("describe node denied:\n%s", stdout)
	fields := map[string]string{}
	for _, line := range strings.Split(stdout, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			fields[k] = strings.TrimSpace(v)
		}
	}
	for _, k := range []string{"CPU", "Memory", "Uptime"} {
		if fields[k] != "-" {
			t.Errorf("describe %s = %q, want \"-\"", k, fields[k])
		}
	}
}
