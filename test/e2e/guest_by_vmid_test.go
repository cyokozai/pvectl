package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// guestType is one of the two guest kinds, as the tests below run for
// each of them.
type guestType struct {
	api     string // API path segment
	arg     string // TYPE on the command line
	id      string // kind as the result lines print it
	nameKey string // config key of the name
}

var (
	vmType     = guestType{api: "qemu", arg: "vm", id: "virtualmachine", nameKey: "name"}
	lxcType    = guestType{api: "lxc", arg: "lxc", id: "linuxcontainer", nameKey: "hostname"}
	guestTypes = []guestType{vmType, lxcType}
)

func (g guestType) guest(vmid int, name, status string, cores, memory int) pvefake.Guest {
	return pvefake.Guest{
		VMID: vmid, Name: name, Node: "pve1", Type: g.api, Status: status,
		Config: map[string]any{
			g.nameKey: name, "cores": fmt.Sprint(cores), "memory": fmt.Sprint(memory), "agent": "1",
		},
	}
}

// newTwinsEnv has two guests named web (vmid 120 and 140) and one named
// db (vmid 130), all of kind g (#158).
func newTwinsEnv(t *testing.T, g guestType) *env {
	t.Helper()
	e := newEnv(t)
	e.server.AddNode("pve1", "online")
	e.server.AddNode("pve2", "online")
	e.server.AddGuest(g.guest(120, "web", "running", 2, 2048))
	e.server.AddGuest(g.guest(130, "db", "stopped", 4, 4096))
	e.server.AddGuest(g.guest(140, "web", "stopped", 2, 2048))
	return e
}

func mustRun(t *testing.T, e *env, args ...string) string {
	t.Helper()
	stdout, stderr, err := e.run(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\nstderr: %s", args, err, stderr)
	}
	return stdout
}

func TestGetByVMID(t *testing.T) {
	const (
		header = "NAME VMID NODE STATUS vCPUS MEMORY\n"
		web120 = "web 120 pve1 running 2 2048Mi\n"
		db130  = "db 130 pve1 stopped 4 4096Mi\n"
		web140 = "web 140 pve1 stopped 2 2048Mi\n"
	)
	for _, g := range guestTypes {
		for _, tc := range []struct {
			names []string
			want  string
		}{
			{[]string{"120"}, header + web120},
			{[]string{"120", "db", "140"}, header + web120 + db130 + web140},
			{[]string{"db", "130"}, header + db130},
			{[]string{"130", "db", "130"}, header + db130},
		} {
			t.Run(g.arg+"/"+strings.Join(tc.names, " "), func(t *testing.T) {
				e := newTwinsEnv(t, g)
				stdout := mustRun(t, e, append([]string{"get", g.arg}, tc.names...)...)
				var got strings.Builder
				for line := range strings.Lines(stdout) {
					got.WriteString(strings.Join(strings.Fields(line), " ") + "\n")
				}
				if got.String() != tc.want {
					t.Errorf("stdout:\n%s\nwant:\n%s", got.String(), tc.want)
				}
			})
		}
	}
}

// Every command that takes a name takes a vmid, and its result line says
// which of the same-named guests it was. A guest the cluster list does
// not have yet is reached the same way.
func TestCommandsReachAGuestByVMID(t *testing.T) {
	for _, g := range guestTypes {
		path := "/api2/json/nodes/pve1/" + g.api + "/140"
		for _, tc := range []struct {
			args    []string
			stdout  string
			request string
		}{
			{[]string{"get", g.arg, "140", "-o", "name"}, g.id + "/web\n", "GET " + path + "/config"},
			{[]string{"start", g.arg, "140"}, g.id + "/web (vmid 140) started\n", "POST " + path + "/status/start"},
			{[]string{"stop", g.arg, "140"}, g.id + "/web (vmid 140) stopped\n", "POST " + path + "/status/stop"},
			{[]string{"delete", g.arg, "140"}, g.id + "/web (vmid 140) deleted\n", "DELETE " + path},
			{[]string{"migrate", g.arg, "140", "--to", "pve2"},
				g.id + "/web (vmid 140) migrated from pve1 to pve2\n", "POST " + path + "/migrate"},
		} {
			for _, unlisted := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/unlisted=%v", strings.Join(tc.args, " "), unlisted), func(t *testing.T) {
					e := newTwinsEnv(t, g)
					web := g.guest(140, "web", "stopped", 2, 2048)
					web.Unlisted = unlisted
					e.server.AddGuest(web)
					if stdout := mustRun(t, e, tc.args...); stdout != tc.stdout {
						t.Errorf("stdout = %q, want %q", stdout, tc.stdout)
					}
					if !slices.Contains(e.server.Requests(), tc.request) {
						t.Errorf("no request %q in %q", tc.request, e.server.Requests())
					}
				})
			}
		}
	}
}

// The cluster row of a guest created a moment ago has no name yet; the
// result line still has it.
func TestResultNamesAGuestTheClusterHasNotNamedYet(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newTwinsEnv(t, g)
			e.server.SetClusterStatus(140, "unknown")
			want := g.id + "/web (vmid 140) started\n"
			if stdout := mustRun(t, e, "start", g.arg, "140"); stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
		})
	}
}

func TestDescribeByVMID(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			stdout := mustRun(t, newTwinsEnv(t, g), "describe", g.arg, "140")
			got := strings.Join(strings.Fields(stdout), " ")
			if !strings.HasPrefix(got, "Name: web ") || !strings.Contains(got, " VMID: 140 ") {
				t.Errorf("stdout is not the description of vmid 140:\n%s", stdout)
			}
		})
	}
}

func TestExecByVMID(t *testing.T) {
	for _, unlisted := range []bool{false, true} {
		t.Run(fmt.Sprintf("unlisted=%v", unlisted), func(t *testing.T) {
			e := newTwinsEnv(t, vmType)
			web := vmType.guest(140, "web", "running", 2, 2048)
			web.Unlisted = unlisted
			e.server.AddGuest(web)
			e.server.SetExec(pvefake.ExecScript{Stdout: "ok\n"})
			if stdout := mustRun(t, e, "exec", "vm", "140", "--", "true"); stdout != "ok\n" {
				t.Errorf("stdout = %q", stdout)
			}
			if !e.server.SawRequest("POST", "/api2/json/nodes/pve1/qemu/140/agent/exec") {
				t.Errorf("exec did not reach vmid 140: %q", e.server.Requests())
			}
		})
	}
}

// An ambiguous name fails with a command that works.
func TestAmbiguousNameSuggestsAVMID(t *testing.T) {
	for _, g := range guestTypes {
		for _, tc := range []struct {
			args []string
			hint string // "": no command would work
		}{
			{[]string{"get", g.arg, "web"}, "pvectl get " + g.arg + " 120"},
			{[]string{"describe", g.arg, "web"}, "pvectl describe " + g.arg + " 120"},
			{[]string{"start", g.arg, "web"}, "pvectl start " + g.arg + " 120"},
			{[]string{"stop", g.arg, "web"}, "pvectl stop " + g.arg + " 120"},
			{[]string{"delete", g.arg, "web"}, "pvectl delete " + g.arg + " 120"},
			{[]string{"migrate", g.arg, "web", "--to", "pve2"}, "pvectl migrate " + g.arg + " 120 --to pve2"},
			{[]string{"exec", g.arg, "web", "--", "true"}, map[string]string{"vm": "pvectl exec vm 120 -- COMMAND"}[g.arg]},
			{[]string{"migrate", g.arg, "web", "--to", "pve2", "--online"},
				"pvectl migrate " + g.arg + " 120 --to pve2" + map[string]string{"vm": " --online"}[g.arg]},
		} {
			t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
				e := newTwinsEnv(t, g)
				_, _, err := e.run(t, tc.args...)
				want := g.id + ` "web" matches vmids 120 (node pve1), 140 (node pve1)`
				if tc.hint != "" {
					want += "; name one by its vmid, for example: " + tc.hint
				}
				if err == nil || err.Error() != want {
					t.Errorf("error = %v\nwant    %s", err, want)
				}
				assertNoWrites(t, e)
			})
		}
	}
}

func TestUnknownNumber(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			_, _, err := newTwinsEnv(t, g).run(t, "get", g.arg, "999")
			want := g.id + ` "999": not found (no guest has that vmid or that name)`
			if err == nil || err.Error() != want {
				t.Errorf("error = %v, want %s", err, want)
			}
		})
	}
}

// A number is a vmid first and a name second, wherever the guest with
// that vmid is listed.
func TestNumberIsAVMIDBeforeAName(t *testing.T) {
	for _, g := range guestTypes {
		for _, unlisted := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/vmid wins/unlisted=%v", g.arg, unlisted), func(t *testing.T) {
				e := newTwinsEnv(t, g)
				web := g.guest(140, "web", "stopped", 2, 2048)
				web.Unlisted = unlisted
				e.server.AddGuest(web)
				e.server.AddGuest(g.guest(150, "140", "stopped", 1, 512))
				mustRun(t, e, "delete", g.arg, "140")
				if e.server.Guest(140) != nil || e.server.Guest(150) == nil {
					t.Error("delete 140 must take vmid 140 and leave the guest named 140")
				}
			})
		}
		t.Run(g.arg+"/name when no guest has the vmid", func(t *testing.T) {
			e := newTwinsEnv(t, g)
			e.server.AddGuest(g.guest(150, "777", "stopped", 1, 512))
			if stdout := mustRun(t, e, "get", g.arg, "777"); !strings.Contains(stdout, "150") {
				t.Errorf("stdout = %q, want vmid 150 in it", stdout)
			}
		})
	}
}

// TYPE still picks the kind. A vmid of the other kind is not acted on,
// and the error gives the command that reaches it.
func TestVMIDOfTheOtherKind(t *testing.T) {
	for _, tc := range []struct{ typed, owner guestType }{{vmType, lxcType}, {lxcType, vmType}} {
		kind := map[string]string{"vm": "VirtualMachine", "lxc": "LinuxContainer"}[tc.owner.arg]
		for _, verb := range []string{"get", "delete"} {
			t.Run(verb+" "+tc.typed.arg, func(t *testing.T) {
				e := newEnv(t)
				e.server.AddNode("pve1", "online")
				e.server.AddGuest(tc.owner.guest(900, "cache", "stopped", 1, 512))
				_, _, err := e.run(t, verb, tc.typed.arg, "900")
				want := fmt.Sprintf(`%s "900": not found (vmid 900 is a %s); use: pvectl %s %s 900`,
					tc.typed.id, kind, verb, tc.owner.arg)
				if err == nil || err.Error() != want {
					t.Errorf("error = %v\nwant    %s", err, want)
				}
				assertNoWrites(t, e)
			})
		}
		t.Run("a name of the typed kind still matches/"+tc.typed.arg, func(t *testing.T) {
			e := newEnv(t)
			e.server.AddNode("pve1", "online")
			e.server.AddGuest(tc.owner.guest(900, "cache", "stopped", 1, 512))
			e.server.AddGuest(tc.typed.guest(901, "900", "stopped", 1, 512))
			if stdout := mustRun(t, e, "get", tc.typed.arg, "900"); !strings.Contains(stdout, "901") {
				t.Errorf("stdout = %q, want vmid 901 in it", stdout)
			}
		})
	}
}

// Once "db" is deleted, vmid 130 is gone. The second argument means the
// same guest and must not fall through to the guest named 130.
func TestDeleteTheSameGuestTwice(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newTwinsEnv(t, g)
			e.server.AddGuest(g.guest(150, "130", "stopped", 1, 512))
			want := g.id + "/db deleted\n"
			if stdout := mustRun(t, e, "delete", g.arg, "db", "130"); stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
			if e.server.Guest(130) != nil || e.server.Guest(150) == nil {
				t.Error("want vmid 130 deleted and the guest named 130 left alone")
			}
		})
	}
}

// One argument that does not resolve keeps the command from acting on
// any, wherever it stands.
func TestNothingIsDoneWhenAnArgumentDoesNotResolve(t *testing.T) {
	for _, g := range guestTypes {
		for _, verb := range []string{"delete", "start", "stop"} {
			for _, args := range [][]string{{"db", "nope", "140"}, {"db", "902"}, {"db", "web"}} {
				t.Run(verb+" "+g.arg+" "+strings.Join(args, " "), func(t *testing.T) {
					e := newTwinsEnv(t, g)
					stdout, _, err := e.run(t, append([]string{verb, g.arg}, args...)...)
					if err == nil || stdout != "" {
						t.Errorf("stdout = %q, error = %v, want no output and a failure", stdout, err)
					}
					assertNoWrites(t, e)
				})
			}
		}
	}
}

// A refusal repeats the argument that worked, not the ambiguous name.
func TestStopHintKeepsTheVMID(t *testing.T) {
	for _, g := range guestTypes {
		_, _, err := newTwinsEnv(t, g).run(t, "delete", g.arg, "120")
		if want := "pvectl stop " + g.arg + " 120"; err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("delete of a running guest: error = %v, want %q in it", err, want)
		}
	}
	_, _, err := newTwinsEnv(t, lxcType).run(t, "migrate", "lxc", "120", "--to", "pve2")
	if want := "pvectl stop lxc 120"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("migrate of a running container: error = %v, want %q in it", err, want)
	}
}

// metadata.name in a manifest is a name, never a vmid.
func TestManifestNameIsNotAVMID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vm.yaml")
	doc := "apiVersion: pve.io/v1alpha1\nkind: VirtualMachine\nmetadata:\n  name: \"140\"\nspec:\n  targetNode: pve1\n"
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	e := newTwinsEnv(t, vmType)
	if _, _, err := e.run(t, "delete", "-f", path); err == nil {
		t.Error("delete -f of a name no VM has: error = nil, want not found")
	}
	assertNoWrites(t, e)
}

// A vmid costs no more API calls than a name: for a guest in the cluster
// list, and for one only its node lists.
func TestLookupByVMIDCostsTheSameCalls(t *testing.T) {
	for _, g := range guestTypes {
		for _, unlisted := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/unlisted=%v", g.arg, unlisted), func(t *testing.T) {
				requests := func(arg string) []string {
					e := newTwinsEnv(t, g)
					db := g.guest(130, "db", "stopped", 4, 4096)
					db.Unlisted = unlisted
					e.server.AddGuest(db)
					mustRun(t, e, "get", g.arg, arg)
					return e.server.Requests()
				}
				byName, byVMID := requests("db"), requests("130")
				t.Logf("%d requests: %q", len(byVMID), byVMID)
				if !slices.Equal(byName, byVMID) {
					t.Errorf("requests by vmid = %q\nby name = %q", byVMID, byName)
				}
			})
		}
	}
}

func assertNoWrites(t *testing.T, e *env) {
	t.Helper()
	for _, r := range e.server.Requests() {
		if !strings.HasPrefix(r, "GET ") {
			t.Errorf("unexpected write: %s", r)
		}
	}
}
