package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// secretBlocks holds, per kind, where its spec takes login secrets.
var secretBlocks = map[string]string{"vm": "cloudInit", "lxc": "root"}

// delete -f stops at a manifest that apply -f refuses, before it reads
// anything from the cluster. With spec.vmid misspelled, the name alone
// would pick a guest that the manifest does not mean.
func TestDeleteManifestRefusesWhatApplyRefuses(t *testing.T) {
	for _, g := range guestTypes {
		valid := guestDoc(g, "web", "")
		for _, tc := range []struct{ name, doc, want string }{
			{"misspelled vmid", valid + "  vmdi: 904\n", `unknown field "vmdi"`},
			{"unknown nested field", valid + "  networks:\n    - name: net0\n      bridge: vmbr0\n      vlan: 5\n", `unknown field "vlan"`},
			{"missing required field", strings.Replace(valid, "targetNode: pve1", "startOnBoot: true", 1), "spec.targetNode is required"},
			{"empty spec", valid[:strings.Index(valid, "spec:")] + "spec:\n", "the spec is empty"},
			{"wrong type", valid + "  startOnBoot: sometimes\n", "a value has the wrong type"},
			{"vmid out of range", guestDoc(g, "web", "99"), "spec.vmid must be >= 100, got 99"},
			{"vmid 0 is not the same as none", guestDoc(g, "web", "0"), "spec.vmid must be >= 100, got 0"},
			{"replaced field", valid + "  " + secretBlocks[g.arg] + ":\n    password: x\n", `unknown field "password"`},
		} {
			for _, second := range []bool{false, true} {
				t.Run(g.arg+"/"+tc.name+map[bool]string{true: "/second document"}[second], func(t *testing.T) {
					e := newNodesEnv(t, g.guest(903, "web", "stopped", 1, 512), g.guest(905, "db", "stopped", 1, 512))
					docs := []string{tc.doc}
					if second {
						docs = []string{guestDoc(g, "db", ""), tc.doc}
					}
					path := writeDocs(t, docs...)
					if _, _, err := e.run(t, "apply", "--dry-run=client", "-f", path); err == nil {
						t.Fatal("apply accepts the manifest, so it does not test what this test is for")
					}

					stdout, _, err := e.run(t, "delete", "-f", path)
					if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), path) {
						t.Errorf("stdout = %q, error = %v\nwant    %s: ... %s", stdout, err, path, tc.want)
					}
					if got := e.server.Requests(); len(got) > 0 {
						t.Errorf("requests = %q, want none", got)
					}
				})
			}
		}
	}
}

func TestDeleteManifestWithNoObjects(t *testing.T) {
	e := newNodesEnv(t, vmType.guest(120, "web", "stopped", 1, 512))
	path := writeDocs(t, "# nothing here\n")
	for _, verb := range []string{"apply", "delete"} {
		if _, _, err := e.run(t, verb, "-f", path); err == nil || err.Error() != "no objects found in the given files" {
			t.Errorf("%s: error = %v, want no objects found", verb, err)
		}
	}
}

// What only an apply uses does not stand in the way of a delete: the
// secret and the key file may be gone, and a create-only field may be
// missing.
func TestDeleteManifestNeedsNothingFromThisMachine(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newNodesEnv(t, g.guest(120, "web", "stopped", 1, 512))
			doc := guestDoc(g, "web", "120") + "  " + secretBlocks[g.arg] + ":\n" +
				"    passwordFrom: env:PVECTL_TEST_UNSET\n    sshKeysFrom:\n      file: gone.pub\n"
			if g == vmType {
				doc += "    storage: gone-storage\n"
			}
			want := g.id + "/web deleted\n"
			if stdout := mustRun(t, e, "delete", "-f", writeDocs(t, doc)); stdout != want {
				t.Errorf("stdout = %q, want %q", stdout, want)
			}
		})
	}
}

// Every example that apply takes, delete takes too.
func TestDeleteManifestAcceptsTheExamples(t *testing.T) {
	paths, err := filepath.Glob("../../examples/*.yaml")
	if err != nil || len(paths) == 0 {
		t.Fatalf("examples = %q, error = %v", paths, err)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			if data, err := os.ReadFile(path); err != nil || strings.Contains(string(data), "kind: Config") {
				t.Skipf("not a manifest (read error: %v)", err)
			}
			e := newNodesEnv(t)
			_, _, err := e.run(t, "delete", "-f", path)
			if err == nil || !strings.HasSuffix(err.Error(), ": not found") {
				t.Errorf("error = %v, want only that the guest is not found", err)
			}
		})
	}
}

// A value in the wrong place can be a password.
func TestDeleteManifestCheckQuotesNoSecret(t *testing.T) {
	for _, g := range guestTypes {
		valid, block := guestDoc(g, "web", ""), "  "+secretBlocks[g.arg]+":\n"
		docs := map[string]string{
			"wrong type":        valid + "  startOnBoot: hunter2-secret\n",
			"plain password":    valid + block + "    password: hunter2-secret\n",
			"not a reference":   valid + block + "    passwordFrom: hunter2-secret\n",
			"block is a string": valid + "  " + secretBlocks[g.arg] + ": hunter2-secret\n",
		}
		if g == lxcType {
			docs["url without a file"] = valid + "  osTemplate:\n    url: https://user:hunter2-secret@example.com/\n"
			docs["url of another scheme"] = valid + "  osTemplate:\n    url: ftp://user:hunter2-secret@example.com/a.tar\n"
		}
		for name, doc := range docs {
			t.Run(g.arg+"/"+name, func(t *testing.T) {
				e := newNodesEnv(t, g.guest(120, "web", "stopped", 1, 512))
				_, stderr, err := e.run(t, "delete", "-f", writeDocs(t, doc))
				if err == nil || strings.Contains(stderr+err.Error(), "hunter2") {
					t.Errorf("error = %v, want one that does not quote the value", err)
				}
				assertNoWrites(t, e)
			})
		}
	}
}
