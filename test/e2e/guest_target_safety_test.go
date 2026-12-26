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

func otherKind(g guestType) guestType {
	if g == vmType {
		return lxcType
	}
	return vmType
}

// The commands that act on a guest take a number for a vmid only. The
// guest that has the number as its name is left alone, and the error
// gives the command that does reach it.
func TestActingCommandsNeverTakeANumberForAName(t *testing.T) {
	for _, g := range guestTypes {
		path := "/api2/json/nodes/pve1/" + g.api + "/904"
		for _, tc := range []struct{ verb, tail, request string }{
			{"delete", "", "DELETE " + path},
			{"stop", "", "POST " + path + "/status/stop"},
			{"start", "", "POST " + path + "/status/start"},
			{"migrate", " --to pve2", "POST " + path + "/migrate"},
		} {
			for _, unlisted := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s %s/unlisted=%v", tc.verb, g.arg, unlisted), func(t *testing.T) {
					named := g.guest(904, "902", "stopped", 1, 512)
					named.Unlisted = unlisted
					e := newNodesEnv(t, g.guest(903, "web", "stopped", 1, 512), named)
					stdout, _, err := e.run(t, strings.Fields(tc.verb+" "+g.arg+" 902"+tc.tail)...)
					want := fmt.Sprintf(`%s "902": not found (no %s has vmid 902; vmid 904 is named "902"); use: pvectl %s %s 904%s`,
						g.id, kindNames[g.arg], tc.verb, g.arg, tc.tail)
					if err == nil || err.Error() != want {
						t.Fatalf("stdout = %q, error = %v\nwant    %s", stdout, err, want)
					}
					assertNoWrites(t, e)

					runHint(t, e, err)
					if !slices.Contains(e.server.Requests(), tc.request) {
						t.Errorf("the suggested command sent no %s: %q", tc.request, e.server.Requests())
					}
				})
			}
		}
	}
}

// A container cannot be live-migrated, so its command has no --online.
func TestMigrateOnlineOfANumberThatIsAName(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newNodesEnv(t, g.guest(904, "902", "stopped", 1, 512))
			_, _, err := e.run(t, "migrate", g.arg, "902", "--to", "pve2", "--online")
			want := "; use: pvectl migrate " + g.arg + " 904 --to pve2" + map[string]string{"vm": " --online"}[g.arg]
			if err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("error = %v, want it to end in %q", err, want)
			}
			assertNoWrites(t, e)
		})
	}
}

// The second "delete vm 902" does not go on to the guest named 902.
func TestDeleteTheSameNumberAgain(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newNodesEnv(t, g.guest(902, "web", "stopped", 1, 512), g.guest(904, "902", "stopped", 1, 512))
			if want, stdout := g.id+"/web (vmid 902) deleted\n", mustRun(t, e, "delete", g.arg, "902"); stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
			stdout, _, err := e.run(t, "delete", g.arg, "902")
			want := fmt.Sprintf(`%s "902": not found (no %s has vmid 902; vmid 904 is named "902"); use: pvectl delete %s 904`,
				g.id, kindNames[g.arg], g.arg)
			if err == nil || err.Error() != want {
				t.Errorf("second delete: stdout = %q, error = %v\nwant    %s", stdout, err, want)
			}
			if e.server.Guest(904) == nil {
				t.Error("the guest named 902 (vmid 904) was deleted")
			}
		})
	}
}

func TestDeleteANumberThatSeveralGuestsAreNamed(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newNodesEnv(t, g.guest(905, "902", "stopped", 1, 512), g.guest(904, "902", "stopped", 1, 512))
			_, _, err := e.run(t, "delete", g.arg, "902")
			want := fmt.Sprintf(`%s "902": not found (no %s has vmid 902; vmids 904, 905 are named "902"); `+
				`name one by its vmid, for example: pvectl delete %s 904`, g.id, kindNames[g.arg], g.arg)
			if err == nil || err.Error() != want {
				t.Errorf("error = %v\nwant    %s", err, want)
			}
			assertNoWrites(t, e)
		})
	}
}

// The vmid belongs to a guest of the other kind, and a guest of the
// typed kind has it as its name. Neither is a safe guess.
func TestDeleteANumberOfTheOtherKindThatIsAlsoAName(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			other := otherKind(g)
			e := newNodesEnv(t, other.guest(900, "cache", "stopped", 1, 512), g.guest(901, "900", "stopped", 1, 512))
			_, _, err := e.run(t, "delete", g.arg, "900")
			want := fmt.Sprintf(`%s "900": not found (vmid 900 is a %s; vmid 901 is named "900"); use: pvectl delete %s 900; or: pvectl delete %s 901`,
				g.id, kindNames[other.arg], other.arg, g.arg)
			if err == nil || err.Error() != want {
				t.Errorf("error = %v\nwant    %s", err, want)
			}
			assertNoWrites(t, e)
		})
	}
}

// A guest of the other kind that has the number as its name too is no
// better match, so only the one of the typed kind is suggested.
func TestDeleteANumberThatBothKindsAreNamed(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newNodesEnv(t, otherKind(g).guest(903, "902", "stopped", 1, 512), g.guest(904, "902", "stopped", 1, 512))
			_, _, err := e.run(t, "delete", g.arg, "902")
			want := fmt.Sprintf(`%s "902": not found (no %s has vmid 902; vmid 904 is named "902"); use: pvectl delete %s 904`,
				g.id, kindNames[g.arg], g.arg)
			if err == nil || err.Error() != want {
				t.Errorf("error = %v\nwant    %s", err, want)
			}
			assertNoWrites(t, e)
		})
	}
}

// exec finds the guest the same way. It cannot run in a container, so
// there it suggests no command.
func TestExecNeverTakesANumberForAName(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newNodesEnv(t, g.guest(904, "902", "running", 1, 512))
			e.server.SetExec(pvefake.ExecScript{Stdout: "ok\n"})
			stdout, _, err := e.run(t, "exec", g.arg, "902", "--", "true")
			want := fmt.Sprintf(`%s "902": not found (no %s has vmid 902; vmid 904 is named "902")`, g.id, kindNames[g.arg])
			if g == vmType {
				want += "; use: pvectl exec vm 904 -- COMMAND"
			}
			if err == nil || err.Error() != want {
				t.Fatalf("stdout = %q, error = %v\nwant    %s", stdout, err, want)
			}
			assertNoWrites(t, e)
			if g == vmType {
				runHint(t, e, err)
				if !e.server.SawRequest("POST", "/api2/json/nodes/pve1/qemu/904/agent/exec") {
					t.Errorf("the suggested command did not reach vmid 904: %q", e.server.Requests())
				}
			}
		})
	}
}

// The commands that only read still take a number for a name when no
// guest has the vmid.
func TestReadingCommandsStillTakeANumberForAName(t *testing.T) {
	for _, g := range guestTypes {
		for _, verb := range []string{"get", "describe"} {
			t.Run(verb+" "+g.arg, func(t *testing.T) {
				e := newNodesEnv(t, g.guest(904, "902", "stopped", 1, 512))
				if stdout := mustRun(t, e, verb, g.arg, "902"); !strings.Contains(stdout, "904") {
					t.Errorf("stdout = %q, want vmid 904 in it", stdout)
				}
			})
		}
	}
}

// writePinnedManifest is writeGuestManifest with a spec.vmid.
func writePinnedManifest(t *testing.T, g guestType, name, vmid string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "guest.yaml")
	doc := fmt.Sprintf("apiVersion: pve.io/v1alpha1\nkind: %s\nmetadata:\n  name: %q\nspec:\n  targetNode: pve1\n  vmid: %s\n  startOnBoot: true\n",
		kindNames[g.arg], name, vmid)
	if g == lxcType {
		doc += "  unprivileged: false\n"
	}
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// delete -f deletes nothing when the guest of that name is not the one
// spec.vmid declares (#162).
func TestDeleteManifestWithAnotherVMID(t *testing.T) {
	for _, g := range guestTypes {
		for vmid, want := range map[string]string{
			"140": "140", // another guest's
			"999": "999", // no guest's
			"0":   "0",   // never a vmid, but not the same as none
		} {
			t.Run(g.arg+"/"+vmid, func(t *testing.T) {
				e := newNodesEnv(t, g.guest(120, "web", "stopped", 1, 512), g.guest(140, "other", "stopped", 1, 512))
				stdout, _, err := e.run(t, "delete", "-f", writePinnedManifest(t, g, "web", vmid))
				want := g.id + ` "web" matches vmid 120 (node pve1), but the manifest declares spec.vmid ` + want
				if err == nil || err.Error() != want {
					t.Errorf("stdout = %q, error = %v\nwant    %s", stdout, err, want)
				}
				assertNoWrites(t, e)
			})
		}
		t.Run(g.arg+"/several guests of the name", func(t *testing.T) {
			e := newTwinsEnv(t, g)
			_, _, err := e.run(t, "delete", "-f", writePinnedManifest(t, g, "web", "130"))
			want := g.id + ` "web" matches vmids 120 (node pve1), 140 (node pve1), but the manifest declares spec.vmid 130`
			if err == nil || err.Error() != want {
				t.Errorf("error = %v\nwant    %s", err, want)
			}
			assertNoWrites(t, e)
		})
		t.Run(g.arg+"/not a number", func(t *testing.T) {
			e := newTwinsEnv(t, g)
			if _, _, err := e.run(t, "delete", "-f", writePinnedManifest(t, g, "db", "abc")); err == nil {
				t.Error("error = nil, want the manifest rejected")
			}
			assertNoWrites(t, e)
		})
		// The name exists as the other kind only, under another vmid: the
		// error must not suggest deleting that one.
		t.Run(g.arg+"/other kind", func(t *testing.T) {
			e := newNodesEnv(t, otherKind(g).guest(120, "web", "stopped", 1, 512))
			_, _, err := e.run(t, "delete", "-f", writePinnedManifest(t, g, "web", "140"))
			if want := g.id + ` "web": not found`; err == nil || err.Error() != want {
				t.Errorf("error = %v\nwant    %s", err, want)
			}
			assertNoWrites(t, e)
		})
	}
}

// spec.vmid picks one of several guests that share the name, wherever
// that guest is listed yet.
func TestDeleteManifestPicksTheDeclaredVMID(t *testing.T) {
	for _, g := range guestTypes {
		for _, state := range []string{"listed", "nameless", "unlisted"} {
			t.Run(g.arg+"/"+state, func(t *testing.T) {
				e := newTwinsEnv(t, g)
				switch state {
				case "nameless":
					e.server.SetClusterStatus(140, "unknown")
				case "unlisted":
					web := g.guest(140, "web", "stopped", 2, 2048)
					web.Unlisted = true
					e.server.AddGuest(web)
				}
				want := g.id + "/web deleted\n"
				if stdout := mustRun(t, e, "delete", "-f", writePinnedManifest(t, g, "web", "140")); stdout != want {
					t.Errorf("stdout = %q, want %q", stdout, want)
				}
				if e.server.Guest(140) != nil || e.server.Guest(120) == nil {
					t.Error("want vmid 140 deleted and vmid 120 left alone")
				}
			})
		}
	}
}

// apply and diff refuse the same manifest, and pick the declared one of
// several guests that share the name.
func TestApplyAndDiffWithAnotherVMID(t *testing.T) {
	for _, g := range guestTypes {
		for vmid, want := range map[string]string{
			"140": fmt.Sprintf(`%s "web": spec.vmid 140 belongs to %s "other"`, g.id, g.id),
			"999": g.id + ` "web" already exists as vmid 120, but the manifest declares vmid 999`,
		} {
			for _, args := range [][]string{{"apply"}, {"apply", "--dry-run=server"}, {"diff"}} {
				t.Run(g.arg+"/"+vmid+"/"+strings.Join(args, " "), func(t *testing.T) {
					e := newNodesEnv(t, g.guest(120, "web", "stopped", 1, 512), g.guest(140, "other", "stopped", 1, 512))
					stdout, stderr, err := e.run(t, append(args, "-f", writePinnedManifest(t, g, "web", vmid))...)
					if err == nil {
						t.Fatalf("stdout = %q, error = nil, want %s", stdout, want)
					}
					// apply reports each object on stderr, diff in its error.
					if got := stderr + err.Error(); !strings.Contains(got, want) {
						t.Errorf("error = %s\nwant    %s", got, want)
					}
					assertNoWrites(t, e)
				})
			}
		}
		t.Run(g.arg+"/several guests of the name", func(t *testing.T) {
			e := newTwinsEnv(t, g)
			mustRun(t, e, "apply", "-f", writePinnedManifest(t, g, "web", "140"))
			if e.server.Guest(140).Config["onboot"] == nil || e.server.Guest(120).Config["onboot"] != nil {
				t.Errorf("want onboot set on vmid 140 only: %q", e.server.Requests())
			}
		})
	}
}
