package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

var rxHint = regexp.MustCompile("pvectl( --[a-z]+ ('[^']*'|\\\\'|[^ '])+)* [a-z]+ (vm|lxc) [^`);]+")

// runHint runs the command that an error suggests, as a user would.
func runHint(t *testing.T, e *env, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil, want one that suggests a command")
	}
	hint := rxHint.FindString(err.Error())
	if hint == "" {
		t.Fatalf("error %q suggests no command", err)
	}
	t.Logf("%v\nrunning: %s", err, hint)
	words, err := exec.Command("sh", "-c", `printf '%s\n' `+hint).Output()
	if err != nil {
		t.Fatalf("a shell does not take %s: %v", hint, err)
	}
	mustRun(t, e, strings.Split(strings.TrimSpace(string(words)), "\n")[1:]...)
}

func writeGuestManifest(t *testing.T, kind, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "guest.yaml")
	doc := fmt.Sprintf("apiVersion: pve.io/v1alpha1\nkind: %s\nmetadata:\n  name: %q\nspec:\n  targetNode: pve1\n", kind, name)
	if kind == kindNames[lxcType.arg] {
		doc += "  unprivileged: false\n"
	}
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func newNodesEnv(t *testing.T, guests ...pvefake.Guest) *env {
	t.Helper()
	e := newEnv(t)
	e.server.AddNode("pve1", "online")
	e.server.AddNode("pve2", "online")
	for _, g := range guests {
		e.server.AddGuest(g)
	}
	return e
}

var kindNames = map[string]string{"vm": "VirtualMachine", "lxc": "LinuxContainer"}

// The command an error suggests reaches the guest the error is about,
// also when that guest's name is the vmid of another one.
func TestSuggestedCommandReachesTheSameGuest(t *testing.T) {
	for _, g := range guestTypes {
		t.Run("stop before delete -f/"+g.arg, func(t *testing.T) {
			e := newNodesEnv(t, g.guest(140, "prod", "running", 1, 512), g.guest(150, "140", "running", 1, 512))
			_, _, err := e.run(t, "delete", "-f", writeGuestManifest(t, kindNames[g.arg], "140"))
			runHint(t, e, err)
			if got := e.server.Guest(140).Status; got != "running" {
				t.Errorf("prod (vmid 140) is %s, want it left running", got)
			}
			if got := e.server.Guest(150).Status; got != "stopped" {
				t.Errorf("the guest named 140 (vmid 150) is %s, want stopped", got)
			}
		})
	}
	for _, tc := range []struct{ typed, owner guestType }{{vmType, lxcType}, {lxcType, vmType}} {
		t.Run("delete -f of the other kind/"+tc.typed.arg, func(t *testing.T) {
			e := newNodesEnv(t, tc.owner.guest(140, "prod", "stopped", 1, 512), tc.owner.guest(200, "140", "stopped", 1, 512))
			_, _, err := e.run(t, "delete", "-f", writeGuestManifest(t, kindNames[tc.typed.arg], "140"))
			runHint(t, e, err)
			if e.server.Guest(140) == nil {
				t.Error("prod (vmid 140) was deleted")
			}
			if e.server.Guest(200) != nil {
				t.Error("the guest named 140 (vmid 200) is still there")
			}
		})
	}
	t.Run("stop before migrate", func(t *testing.T) {
		e := newNodesEnv(t, lxcType.guest(150, "box", "running", 1, 512))
		_, _, err := e.run(t, "migrate", "lxc", "box", "--to", "pve2")
		if err == nil || !strings.Contains(err.Error(), "`pvectl stop lxc 150`") {
			t.Fatalf("error = %v, want the vmid in the suggested command", err)
		}
		runHint(t, e, err)
		if got := e.server.Guest(150).Status; got != "stopped" {
			t.Errorf("vmid 150 is %s, want stopped", got)
		}
	})
}

// No error suggests a command that Proxmox VE has no way to carry out.
func TestNoSuggestionThatCannotWork(t *testing.T) {
	t.Run("exec in a container", func(t *testing.T) {
		e := newNodesEnv(t, lxcType.guest(150, "box", "running", 1, 512))
		_, _, err := e.run(t, "exec", "vm", "box", "--", "true")
		want := `virtualmachine "box": not found ("box" is a LinuxContainer, vmid 150)`
		if err == nil || err.Error() != want {
			t.Errorf("error = %v\nwant    %s", err, want)
		}
	})
	t.Run("live migration of a container", func(t *testing.T) {
		e := newNodesEnv(t, lxcType.guest(150, "box", "stopped", 1, 512))
		_, _, err := e.run(t, "migrate", "vm", "box", "--to", "pve2", "--online")
		want := `virtualmachine "box": not found ("box" is a LinuxContainer, vmid 150); use: pvectl migrate lxc 150 --to pve2`
		if err == nil || err.Error() != want {
			t.Fatalf("error = %v\nwant    %s", err, want)
		}
		runHint(t, e, err)
		if got := e.server.Guest(150).Node; got != "pve2" {
			t.Errorf("vmid 150 is on %s, want pve2", got)
		}
	})
}

// While the command works on the first guest, somebody else changes the
// second. The command does not touch a guest that is no longer the one
// the argument meant.
func TestLaterGuestChangedMeanwhile(t *testing.T) {
	ops := []struct{ verb, done string }{{"delete", "deleted"}, {"start", "started"}, {"stop", "stopped"}}
	for _, g := range guestTypes {
		other := lxcType
		if g == lxcType {
			other = vmType
		}
		staleRow := g.guest(130, "other", "stopped", 1, 512)
		staleRow.ClusterName = "b"
		staleNameless := g.guest(130, "", "stopped", 1, 512)
		staleNameless.ClusterName = "b"
		// On no node and in no list: what pvectl sees of a deleted guest.
		gone := g.guest(130, "b", "stopped", 1, 512)
		gone.Unlisted, gone.Node = true, "nowhere"
		for _, op := range ops {
			for what, now := range map[string]pvefake.Guest{
				"another name":                       g.guest(130, "other", "stopped", 1, 512),
				"another name, old one still listed": staleRow,
				"no name, old one still listed":      staleNameless,
				"another kind":                       other.guest(130, "b", "stopped", 1, 512),
				"gone":                               gone,
			} {
				for _, arg := range []string{"b", "130"} {
					t.Run(fmt.Sprintf("%s %s %s/%s", op.verb, g.arg, arg, what), func(t *testing.T) {
						e := newNodesEnv(t, g.guest(120, "a", "stopped", 1, 512), g.guest(130, "b", "stopped", 1, 512))
						e.server.AfterNext(op.verb, func() { e.server.AddGuest(now) })
						stdout, _, err := e.run(t, op.verb, g.arg, "a", arg)
						if want := g.id + "/a " + op.done + "\n"; stdout != want {
							t.Errorf("stdout = %q, want %q", stdout, want)
						}
						want := fmt.Sprintf(`vmid 130 is no longer %s "b": it changed after pvectl looked it up, so nothing was done to it`, g.id)
						if err == nil || err.Error() != want {
							t.Errorf("error = %v\nwant    %s", err, want)
						}
						for _, r := range e.server.Requests() {
							if !strings.HasPrefix(r, "GET ") && strings.Contains(r, "/130") {
								t.Errorf("unexpected write: %s", r)
							}
						}
					})
				}
			}
		}

		t.Run("moved to another node/"+g.arg, func(t *testing.T) {
			e := newNodesEnv(t, g.guest(120, "a", "stopped", 1, 512), g.guest(130, "b", "stopped", 1, 512))
			moved := g.guest(130, "b", "stopped", 1, 512)
			moved.Node = "pve2"
			e.server.AfterNext("start", func() { e.server.AddGuest(moved) })
			mustRun(t, e, "start", g.arg, "a", "b")
			if want := "/api2/json/nodes/pve2/" + g.api + "/130/status/start"; !e.server.SawRequest("POST", want) {
				t.Errorf("no POST %s in %q", want, e.server.Requests())
			}
		})

		// The placeholder is no name, so a guest without a name that gets
		// one in the cluster list has not changed.
		t.Run("still without a name/"+g.arg, func(t *testing.T) {
			nameless := g.guest(130, "", "stopped", 1, 512)
			e := newNodesEnv(t, g.guest(120, "a", "stopped", 1, 512), nameless)
			nameless.ClusterName = placeholder(g, 130)
			e.server.AfterNext("start", func() { e.server.AddGuest(nameless) })
			mustRun(t, e, "start", g.arg, "a", "130")
		})
	}
}

// While the command looks up the second guest, which only its node lists
// so far, somebody else gives the vmid of the first to another guest.
func TestFirstGuestChangedDuringTheLookups(t *testing.T) {
	for _, g := range guestTypes {
		refusal := fmt.Sprintf(`vmid 120 is no longer %s "a": it changed after pvectl looked it up, so nothing was done to it`, g.id)
		newChanging := func(t *testing.T) *env {
			fresh := g.guest(130, "b", "stopped", 1, 512)
			fresh.Unlisted = true
			e := newNodesEnv(t, g.guest(120, "a", "stopped", 1, 512), fresh)
			e.server.AfterNext("list", func() { e.server.AddGuest(g.guest(120, "other", "stopped", 1, 512)) })
			return e
		}
		for _, args := range [][]string{
			{"delete", g.arg, "a", "b"},
			{"delete", g.arg, "120", "b"},
			{"start", g.arg, "a", "b"},
			{"stop", g.arg, "a", "b"},
			{"describe", g.arg, "a", "b"},
			{"describe", g.arg, "120", "b"},
			{"delete", "-f", writeDocs(t, guestDoc(g, "a", ""), guestDoc(g, "b", ""))},
			{"delete", "-f", writeDocs(t, guestDoc(g, "a", "120"), guestDoc(g, "b", ""))},
		} {
			t.Run(g.arg+"/"+strings.Join(args[:2], " ")+"/"+args[len(args)-2], func(t *testing.T) {
				e := newChanging(t)
				stdout, _, err := e.run(t, args...)
				if err == nil || err.Error() != refusal || stdout != "" {
					t.Errorf("stdout = %q, error = %v\nwant    %s", stdout, err, refusal)
				}
				assertNoWrites(t, e)
			})
		}
	}
}

var rxDescribesA = regexp.MustCompile(`(?m)^Name:\s+a$`)

// describe shows no guest that took the vmid of a later argument while
// it was at work on the earlier ones.
func TestDescribeLaterGuestChangedMeanwhile(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			fresh := g.guest(120, "a", "stopped", 1, 512)
			fresh.Unlisted = true
			e := newNodesEnv(t, fresh, g.guest(130, "b", "stopped", 1, 512))
			e.server.AfterNext("list", func() { e.server.AddGuest(g.guest(130, "other", "stopped", 1, 512)) })
			stdout, _, err := e.run(t, "describe", g.arg, "a", "b")
			if err == nil || !strings.Contains(err.Error(), "vmid 130 is no longer") {
				t.Errorf("error = %v, want vmid 130 refused", err)
			}
			if !rxDescribesA.MatchString(stdout) || strings.Contains(stdout, "other") {
				t.Errorf("stdout = %q, want guest a and not the guest named other", stdout)
			}
		})
	}
}

// The check costs one read for each guest, the cluster list again after
// each write, and nothing for a single guest.
func TestLaterGuestCheckCost(t *testing.T) {
	for _, g := range guestTypes {
		reads := func(args ...string) []string {
			e := newNodesEnv(t, g.guest(120, "a", "stopped", 1, 512), g.guest(130, "b", "stopped", 1, 512))
			mustRun(t, e, append([]string{"start", g.arg}, args...)...)
			return slices.DeleteFunc(e.server.Requests(), func(r string) bool {
				return !strings.HasPrefix(r, "GET ") || strings.Contains(r, "/tasks/")
			})
		}
		list := "GET /api2/json/cluster/resources"
		if got, want := reads("a"), []string{list}; !slices.Equal(got, want) {
			t.Errorf("start %s a reads %q, want %q", g.arg, got, want)
		}
		configA := "GET /api2/json/nodes/pve1/" + g.api + "/120/config"
		configB := "GET /api2/json/nodes/pve1/" + g.api + "/130/config"
		if got, want := reads("a", "b"), []string{list, configA, list, configB}; !slices.Equal(got, want) {
			t.Errorf("start %s a b reads %q, want %q", g.arg, got, want)
		}
		// Given twice, it is one guest, but both lookups took their time.
		if got, want := reads("a", "120"), []string{list, configA}; !slices.Equal(got, want) {
			t.Errorf("start %s a 120 reads %q, want %q", g.arg, got, want)
		}
	}
}

// placeholder is the name Proxmox VE lists a guest under until pvestatd
// has read its config (#127).
func placeholder(g guestType, vmid int) string {
	if g == lxcType {
		return fmt.Sprintf("CT%d", vmid)
	}
	return fmt.Sprintf("VM %d", vmid)
}

func TestResultHasTheNameNotThePlaceholder(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			web := g.guest(140, "web", "stopped", 1, 512)
			web.ClusterName = placeholder(g, 140)
			want := g.id + "/web (vmid 140) started\n"
			if stdout := mustRun(t, newNodesEnv(t, web), "start", g.arg, "140"); stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
		})
	}
}
