package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// guestDoc is one manifest document; vmid is left out if it is "".
func guestDoc(g guestType, name, vmid string) string {
	doc := fmt.Sprintf("apiVersion: pve.io/v1alpha1\nkind: %s\nmetadata:\n  name: %q\nspec:\n  targetNode: pve1\n", kindNames[g.arg], name)
	if vmid != "" {
		doc += "  vmid: " + vmid + "\n"
	}
	if g == lxcType {
		doc += "  unprivileged: false\n"
	}
	return doc
}

func writeDocs(t *testing.T, docs ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "guests.yaml")
	if err := os.WriteFile(path, []byte(strings.Join(docs, "---\n")), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// delete -f deletes nothing unless every document says which guest it
// means. Deleting the first one can make the name of a later one unique.
func TestDeleteManifestsAllOrNothing(t *testing.T) {
	for _, g := range guestTypes {
		for _, tc := range []struct{ name, first, second, want string }{
			{"ambiguous name", guestDoc(g, "web", "120"), guestDoc(g, "web", ""),
				g.id + ` "web" matches vmids 120 (node pve1), 140 (node pve1)`},
			{"another vmid", guestDoc(g, "db", "130"), guestDoc(g, "web", "150"),
				"the manifest declares spec.vmid 150"},
			{"unknown name", guestDoc(g, "db", ""), guestDoc(g, "nope", ""), g.id + ` "nope": not found`},
			{"vmid is not a number", guestDoc(g, "db", ""), guestDoc(g, "web", "abc"), "spec.vmid"},
			{"no name", guestDoc(g, "db", ""), guestDoc(g, "", ""), "metadata.name is required"},
			{"kind that cannot be deleted", guestDoc(g, "db", ""),
				"apiVersion: pve.io/v1alpha1\nkind: Node\nmetadata:\n  name: pve1\n", "delete"},
		} {
			t.Run(g.arg+"/"+tc.name, func(t *testing.T) {
				e := newTwinsEnv(t, g)
				e.server.AddGuest(g.guest(120, "web", "stopped", 1, 512))
				stdout, _, err := e.run(t, "delete", "-f", writeDocs(t, tc.first, tc.second))
				if err == nil || !strings.Contains(err.Error(), tc.want) || stdout != "" {
					t.Errorf("stdout = %q, error = %v, want %s", stdout, err, tc.want)
				}
				assertNoWrites(t, e)
			})
		}
	}
}

func TestDeleteManifestsInOrderAndOnce(t *testing.T) {
	e := newNodesEnv(t, vmType.guest(120, "web", "stopped", 1, 512), lxcType.guest(130, "web", "stopped", 1, 512))
	path := writeDocs(t, guestDoc(lxcType, "web", ""), guestDoc(vmType, "web", "120"), guestDoc(vmType, "web", ""))
	want := "linuxcontainer/web deleted\nvirtualmachine/web deleted\n"
	if stdout := mustRun(t, e, "delete", "-f", path); stdout != want {
		t.Errorf("stdout = %q, want %q", stdout, want)
	}
}

// The guest of a later document is checked again before its turn.
func TestDeleteManifestsLaterGuestChangedMeanwhile(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newNodesEnv(t, g.guest(120, "a", "stopped", 1, 512), g.guest(130, "b", "stopped", 1, 512))
			stale := g.guest(130, "other", "stopped", 1, 512)
			stale.ClusterName = "b"
			e.server.AfterNext("delete", func() { e.server.AddGuest(stale) })
			_, _, err := e.run(t, "delete", "-f", writeDocs(t, guestDoc(g, "a", ""), guestDoc(g, "b", "130")))
			if err == nil || !strings.Contains(err.Error(), "vmid 130 is no longer") {
				t.Errorf("error = %v, want vmid 130 refused", err)
			}
			if e.server.Guest(130) == nil {
				t.Error("vmid 130 was deleted")
			}
		})
	}
}

// A guest created a moment ago is listed without a name. A manifest or an
// argument without one must not mean it.
func TestDeleteWithoutANameDoesNotTakeANamelessGuest(t *testing.T) {
	for _, g := range guestTypes {
		newNameless := func(t *testing.T) *env {
			e := newNodesEnv(t, g.guest(120, "fresh", "stopped", 1, 512))
			e.server.SetClusterStatus(120, "unknown")
			return e
		}
		t.Run(g.arg+"/manifest", func(t *testing.T) {
			e := newNameless(t)
			path := writeDocs(t, guestDoc(g, "", ""))
			stdout, _, err := e.run(t, "delete", "-f", path)
			if want := path + ": metadata.name is required"; err == nil || err.Error() != want {
				t.Errorf("stdout = %q, error = %v\nwant    %s", stdout, err, want)
			}
			if got := e.server.Requests(); len(got) > 0 {
				t.Errorf("requests = %q, want none", got)
			}
		})
		for _, args := range [][]string{
			{"delete", g.arg, ""}, {"start", g.arg, ""}, {"stop", g.arg, ""}, {"migrate", g.arg, "", "--to", "pve2"},
			{"exec", g.arg, "", "--", "true"},
		} {
			t.Run(g.arg+"/argument/"+args[0], func(t *testing.T) {
				e := newNameless(t)
				stdout, _, err := e.run(t, args...)
				if want := g.id + ` "": not found`; err == nil || err.Error() != want {
					t.Errorf("stdout = %q, error = %v\nwant    %s", stdout, err, want)
				}
				assertNoWrites(t, e)
			})
		}
	}
}

// A spec can hold a password, so an error about it quotes no value.
func TestDeleteManifestErrorQuotesNoValue(t *testing.T) {
	head := "apiVersion: pve.io/v1alpha1\nkind: VirtualMachine\nmetadata:\n  name: web\n"
	for name, tc := range map[string]struct{ spec, want string }{
		"spec": {"spec: hunter2-secret\n", "line 5: spec must be a mapping with the fields targetNode, "},
		"vmid": {"spec:\n  vmid: hunter2-secret\n", "line 6: spec.vmid must be a whole number, like 2\n"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTwinsEnv(t, vmType)
			path := writeDocs(t, head+tc.spec)
			_, _, err := e.run(t, "delete", "-f", path)
			want := path + ": invalid spec for VirtualMachine: " + tc.want
			hint := "\n  hint: a guest can be deleted without its manifest, by its vmid: pvectl delete vm VMID"
			if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), hint) || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error = %v\nwant    %s ... %s", err, want, hint)
			}
			assertNoWrites(t, e)
		})
	}
}

// Digits that are no vmid as Proxmox VE writes one are not a name either
// for the commands that act on a guest.
func TestActingCommandsRefuseDigitsThatAreNoVMID(t *testing.T) {
	for _, g := range guestTypes {
		for _, digits := range []string{"0120", "0", "99999999999999999999"} {
			for _, tc := range []struct {
				verb   string
				tail   []string
				hinted string
			}{
				{"delete", nil, "delete " + g.arg + " 300"},
				{"stop", nil, "stop " + g.arg + " 300"},
				{"start", nil, "start " + g.arg + " 300"},
				{"migrate", []string{"--to", "pve2"}, "migrate " + g.arg + " 300 --to pve2"},
				{"exec", []string{"--", "true"}, map[string]string{"vm": "exec vm 300 -- COMMAND"}[g.arg]},
			} {
				t.Run(tc.verb+" "+g.arg+" "+digits, func(t *testing.T) {
					e := newNodesEnv(t, g.guest(120, "web", "stopped", 1, 512))
					args := append([]string{tc.verb, g.arg, digits}, tc.tail...)
					invalid := fmt.Sprintf(`%s %q: not found (%q is not a valid vmid`, g.id, digits, digits)
					if _, _, err := e.run(t, args...); err == nil || err.Error() != invalid+")" {
						t.Errorf("error = %v\nwant    %s)", err, invalid)
					}

					e.server.AddGuest(g.guest(300, digits, "stopped", 1, 512))
					want := fmt.Sprintf(`%s; vmid 300 is named %q)`, invalid, digits)
					if tc.hinted != "" {
						want += "; use: pvectl " + tc.hinted
					}
					if _, _, err := e.run(t, args...); err == nil || err.Error() != want {
						t.Errorf("error = %v\nwant    %s", err, want)
					}
					assertNoWrites(t, e)
				})
			}
		}
		for _, verb := range []string{"get", "describe"} {
			t.Run(verb+" "+g.arg, func(t *testing.T) {
				e := newNodesEnv(t, g.guest(300, "0120", "stopped", 1, 512))
				if stdout := mustRun(t, e, verb, g.arg, "0120"); !strings.Contains(stdout, "300") {
					t.Errorf("stdout = %q, want vmid 300 in it", stdout)
				}
			})
		}
	}
}
