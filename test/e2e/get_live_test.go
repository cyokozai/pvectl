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

// A name matched on two nodes under one vmid is one guest on the move,
// not two guests that share the name: every lookup by name finds it, on
// the node read last, as the table shows it (#154).
func TestNameLookupFindsAGuestListedByTwoNodes(t *testing.T) {
	for _, k := range []struct{ typ, arg, nameKey string }{{"qemu", "vm", "name"}, {"lxc", "lxc", "hostname"}} {
		for _, tc := range []struct {
			args    []string
			request string
		}{
			{[]string{"get", k.arg, "moving"}, "GET /api2/json/nodes/pve2/" + k.typ + "/300/config"},
			{[]string{"stop", k.arg, "moving"}, "POST /api2/json/nodes/pve2/" + k.typ + "/300/status/stop"},
			{[]string{"delete", k.arg, "moving"}, "DELETE /api2/json/nodes/pve2/" + k.typ + "/300"},
		} {
			t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
				e := newEnv(t)
				e.server.AddNode("pve1", "online")
				e.server.AddNode("pve2", "online")
				e.server.AddGuest(pvefake.Guest{
					VMID: 300, Name: "moving", Node: "pve2", AlsoListedOn: "pve1", Type: k.typ,
					Status: "stopped", Unlisted: true,
					Config: map[string]any{k.nameKey: "moving", "cores": "2", "memory": "1024"},
				})
				if _, stderr, err := e.run(t, tc.args...); err != nil {
					t.Fatalf("%v: %v\nstderr: %s", tc.args, err, stderr)
				}
				if !slices.Contains(e.server.Requests(), tc.request) {
					t.Errorf("no request %q in %q", tc.request, e.server.Requests())
				}
			})
		}
	}
}

// Two guests that share a name stay ambiguous, whatever nodes list them.
func TestNameLookupStaysAmbiguousAcrossVMIDs(t *testing.T) {
	for _, k := range []struct{ typ, arg string }{{"qemu", "vm"}, {"lxc", "lxc"}} {
		t.Run(k.arg, func(t *testing.T) {
			e := newEnv(t)
			e.server.AddNode("pve1", "online")
			e.server.AddNode("pve2", "online")
			for vmid, node := range map[int]string{300: "pve1", 301: "pve2"} {
				e.server.AddGuest(pvefake.Guest{
					VMID: vmid, Name: "twin", Node: node, Type: k.typ, Status: "stopped", Unlisted: true,
					Config: map[string]any{"cores": "1", "memory": "512"},
				})
			}
			_, _, err := e.run(t, "get", k.arg, "twin")
			if err == nil || !strings.Contains(err.Error(), "matches vmids 300 (node pve1), 301 (node pve2)") {
				t.Errorf("error = %v, want both vmids named", err)
			}
		})
	}
}

// A guest only a node's own list has can lack a readable config: its
// create is not finished, or it was just deleted. -o yaml and -o json
// leave it out with a warning and print the others (#155). A guest the
// cluster list has, or one asked for by name, still fails the command:
// its spec cannot be printed.
func TestGetSpecOutputWithAnUnreadableConfig(t *testing.T) {
	for _, k := range []struct{ typ, arg, nameKey string }{{"qemu", "vm", "name"}, {"lxc", "lxc", "hostname"}} {
		for _, format := range []string{"yaml", "json"} {
			setup := func(t *testing.T, unlisted bool) *env {
				e := newEnv(t)
				e.server.AddNode("pve1", "online")
				e.server.AddGuest(pvefake.Guest{
					VMID: 300, Name: "steady", Node: "pve1", Type: k.typ, Status: "stopped",
					Config: map[string]any{k.nameKey: "steady", "cores": "2", "memory": "1024"},
				})
				e.server.AddGuest(pvefake.Guest{
					VMID: 301, Name: "fresh", Node: "pve1", Type: k.typ, Status: "stopped",
					Unlisted: unlisted, ConfigMissing: true,
				})
				return e
			}
			t.Run(k.arg+"/"+format+"/unlisted", func(t *testing.T) {
				stdout, stderr, err := setup(t, true).run(t, "get", k.arg, "-o", format)
				if err != nil {
					t.Fatalf("get: %v\nstderr: %s", err, stderr)
				}
				if !strings.Contains(stdout, "steady") || strings.Contains(stdout, "fresh") {
					t.Errorf("stdout must have steady and not fresh:\n%s", stdout)
				}
				if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "Warning: ") {
					t.Errorf("stderr = %q, want one warning line", stderr)
				}
				for _, want := range []string{`"fresh"`, "301", "pve1", "does not exist"} {
					if !strings.Contains(stderr, want) {
						t.Errorf("warning lacks %q: %s", want, stderr)
					}
				}
			})
			t.Run(k.arg+"/"+format+"/in the cluster list", func(t *testing.T) {
				stdout, stderr, err := setup(t, false).run(t, "get", k.arg, "-o", format)
				if err == nil || !strings.Contains(err.Error(), "config not read") {
					t.Errorf("error = %v, want the config read failure", err)
				}
				if stdout != "" || strings.Contains(stderr, "Warning: ") {
					t.Errorf("stdout = %q, stderr = %q, want no objects and no warning", stdout, stderr)
				}
			})
			t.Run(k.arg+"/"+format+"/by name", func(t *testing.T) {
				stdout, _, err := setup(t, true).run(t, "get", k.arg, "fresh", "-o", format)
				if err == nil || stdout != "" {
					t.Errorf("error = %v, stdout = %q, want a failure and no output", err, stdout)
				}
			})
		}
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
