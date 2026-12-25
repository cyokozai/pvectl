package e2e

import (
	"slices"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// Right after a create, start or stop, /cluster/resources is a few
// seconds behind (pvestatd), while the node's own guest list already
// has the result. get must show the result (#141).
func TestGetShowsTheStateRightAfterAnOperation(t *testing.T) {
	kinds := []struct{ typ, arg, nameKey string }{
		{"qemu", "vm", "name"},
		{"lxc", "lxc", "hostname"},
	}
	cases := []struct {
		name          string
		status        string
		clusterStatus string
		unlisted      bool
	}{
		{name: "created, no cluster row", status: "stopped", unlisted: true},
		{name: "created, unmeasured cluster row", status: "stopped", clusterStatus: "unknown"},
		{name: "started", status: "running", clusterStatus: "stopped"},
		{name: "stopped", status: "stopped", clusterStatus: "running"},
	}
	for _, k := range kinds {
		for _, tc := range cases {
			for _, args := range [][]string{
				{"get", k.arg},
				{"get", k.arg, "fresh"},
				{"get", k.arg, "-o", "wide"},
			} {
				t.Run(tc.name+"/"+strings.Join(args, " "), func(t *testing.T) {
					e := newEnv(t)
					e.server.AddNode("pve1", "online")
					e.server.AddNode("pve2", "online")
					e.server.AddGuest(pvefake.Guest{
						VMID: 300, Name: "fresh", Node: "pve2", Type: k.typ,
						Status: tc.status, ClusterStatus: tc.clusterStatus, Unlisted: tc.unlisted,
						Config: map[string]any{k.nameKey: "fresh", "cores": "2", "memory": "1024"},
					})
					stdout, stderr, err := e.run(t, args...)
					if err != nil {
						t.Fatalf("%v: %v\nstderr: %s", args, err, stderr)
					}
					want := "fresh 300 pve2 " + tc.status + " 2 1024Mi"
					var rows []string
					for _, line := range strings.Split(stdout, "\n") {
						f := strings.Fields(line)
						if len(f) >= 6 && f[0] != "NAME" {
							rows = append(rows, strings.Join(f[:6], " "))
						}
					}
					if n := strings.Count(strings.Join(rows, "\n"), want); n != 1 {
						t.Errorf("row %q shown %d times, want once\n%s", want, n, stdout)
					}
				})
			}
		}
	}
}

// A guest on the move, not in the cluster list yet, can be in the guest
// lists of both nodes. get shows it once, as the node read last in the
// node list has it (#152).
func TestGetShowsAGuestListedByTwoNodesOnce(t *testing.T) {
	for _, k := range []struct{ typ, arg string }{{"qemu", "vm"}, {"lxc", "lxc"}} {
		t.Run(k.arg, func(t *testing.T) {
			e := newEnv(t)
			e.server.AddNode("pve1", "online")
			e.server.AddNode("pve2", "online")
			e.server.AddGuest(pvefake.Guest{
				VMID: 300, Name: "moving", Node: "pve1", AlsoListedOn: "pve2", Type: k.typ,
				Status: "stopped", Unlisted: true,
				Config: map[string]any{"cores": "2", "memory": "1024"},
			})
			stdout, stderr, err := e.run(t, "get", k.arg)
			if err != nil {
				t.Fatalf("get %s: %v\nstderr: %s", k.arg, err, stderr)
			}
			var rows []string
			for _, line := range strings.Split(stdout, "\n") {
				if f := strings.Fields(line); len(f) >= 3 && f[1] == "300" {
					rows = append(rows, strings.Join(f[:3], " "))
				}
			}
			if want := []string{"moving 300 pve2"}; !slices.Equal(rows, want) {
				t.Errorf("rows of vmid 300 = %q, want %q\n%s", rows, want, stdout)
			}
		})
	}
}

// A node that refuses its guest list, or whose API does not answer,
// must not take the table away: its guests stay as the cluster list has
// them, and the other nodes' are still brought up to date.
func TestGetFallsBackToTheClusterListPerNode(t *testing.T) {
	e := newEnv(t)
	e.server.AddNode("pve1", "online")
	e.server.PutNode(pvefake.Node{Name: "pve2", Status: "online", GuestsDenied: true})
	for i, node := range []string{"pve1", "pve2"} {
		e.server.AddGuest(pvefake.Guest{
			VMID: 300 + i, Name: "on-" + node, Node: node, Status: "stopped", ClusterStatus: "running",
			Config: map[string]any{"name": "on-" + node, "cores": "1", "memory": "512"},
		})
	}
	stdout, stderr, err := e.run(t, "get", "vm")
	if err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	got := strings.Join(strings.Fields(stdout), " ")
	for _, want := range []string{"on-pve1 300 pve1 stopped", "on-pve2 301 pve2 running"} {
		if !strings.Contains(got, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
}
