package e2e

import (
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// countRequests counts how often the fake saw "METHOD path".
func countRequests(s *pvefake.Server, request string) int {
	n := 0
	for _, r := range s.Requests() {
		if r == request {
			n++
		}
	}
	return n
}

const clusterList = "GET /api2/json/cluster/resources"

// `get vm A B C` resolves three names against one cluster list (#95).
func TestGetSeveralNamesReadsTheClusterListOnce(t *testing.T) {
	e := newEnv(t)
	for i, name := range []string{"a", "b"} {
		e.server.AddGuest(pvefake.Guest{
			VMID: 110 + i, Name: name, Node: "pve1",
			Config: map[string]any{"name": name, "cores": "1", "memory": "512"},
		})
	}

	stdout, stderr, err := e.run(t, "get", "vm", "a", "b", "template-ubuntu")
	if err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	for _, name := range []string{"a", "b", "template-ubuntu"} {
		if !strings.Contains(stdout, name) {
			t.Fatalf("stdout lacks %q:\n%s", name, stdout)
		}
	}
	if got := countRequests(e.server, clusterList); got != 1 {
		t.Fatalf("cluster list read %d times, want 1; requests: %v", got, e.server.Requests())
	}
}
