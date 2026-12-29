package e2e

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/cmd"
)

// secretBlocks holds, per kind, where its spec takes login secrets.
var secretBlocks = map[string]string{"vm": "cloudInit", "lxc": "root"}

// creatableDoc is guestDoc with what a client-side dry-run also requires.
func creatableDoc(g guestType, name, vmid string) string {
	doc := guestDoc(g, name, vmid)
	if g == vmType {
		doc += "  resources:\n    cpu:\n      cores: 1\n    memory: 512\n"
	}
	return doc
}

// delete -f stops at a manifest that apply -f refuses, before it reads
// anything from the cluster. With spec.vmid misspelled, the name alone
// would pick a guest that the manifest does not mean.
func TestDeleteManifestRefusesWhatApplyRefuses(t *testing.T) {
	for _, g := range guestTypes {
		valid := creatableDoc(g, "web", "")
		t.Run(g.arg+"/no mistake", func(t *testing.T) {
			// Else apply would refuse the documents below for another reason.
			mustRun(t, newNodesEnv(t), "apply", "--dry-run=client", "-f", writeDocs(t, valid, creatableDoc(g, "db", "905")))
		})
		for _, tc := range []struct{ name, doc, want string }{
			{"misspelled vmid", valid + "  vmdi: 904\n", `unknown field "vmdi"`},
			{"unknown nested field", valid + "  networks:\n    - name: net0\n      bridge: vmbr0\n      vlan: 5\n", `unknown field "vlan"`},
			{"nested key written twice", valid + "  networks:\n    - name: net0\n      bridge: vmbr0\n      bridge: vmbr1\n", "a key is written twice"},
			{"missing required field", strings.Replace(valid, "targetNode: pve1", "startOnBoot: true", 1), "spec.targetNode is required"},
			{"empty spec", valid[:strings.Index(valid, "spec:")] + "spec:\n", "the spec is empty"},
			{"wrong type", valid + "  startOnBoot: sometimes\n", "spec.startOnBoot must be true or false"},
			{"vmid out of range", creatableDoc(g, "web", "99"), "spec.vmid must be >= 100"},
			{"vmid 0 is not the same as none", creatableDoc(g, "web", "0"), "spec.vmid must be >= 100"},
			{"replaced field", valid + "  " + secretBlocks[g.arg] + ":\n    password: x\n", `unknown field "password"`},
		} {
			for _, second := range []bool{false, true} {
				t.Run(g.arg+"/"+tc.name+map[bool]string{true: "/second document"}[second], func(t *testing.T) {
					e := newNodesEnv(t, g.guest(903, "web", "stopped", 1, 512), g.guest(905, "db", "stopped", 1, 512))
					docs := []string{tc.doc}
					if second {
						docs = []string{creatableDoc(g, "db", ""), tc.doc}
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

// A key outside the spec that pvectl does not know is refused by every
// command that takes a manifest: a vmid there says which guest is meant.
func TestManifestWithAnUnknownKeyOutsideTheSpec(t *testing.T) {
	for _, g := range guestTypes {
		valid := creatableDoc(g, "web", "")
		for _, tc := range []struct{ name, doc, want string }{
			{"top level", "vmid: 904\n" + valid, `line 1: unknown field "vmid"`},
			{"metadata", strings.Replace(valid, "metadata:\n", "metadata:\n  vmid: 904\n", 1), `line 4: unknown field "vmid"`},
			{"a second spec", "Spec: {vmid: 904}\n" + valid, `line 1: unknown field "Spec"`},
			{"a secret in the key", "passwordFrom:hunter2: x\n" + valid, "line 1: unknown field (its name is not shown"},
		} {
			for _, verb := range []string{"apply --dry-run=client", "apply", "diff", "delete"} {
				t.Run(g.arg+"/"+tc.name+"/"+verb, func(t *testing.T) {
					e := newNodesEnv(t, g.guest(903, "web", "stopped", 1, 512))
					path := writeDocs(t, tc.doc)
					stdout, _, err := e.run(t, append(strings.Fields(verb), "-f", path)...)
					if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), path) {
						t.Fatalf("stdout = %q, error = %v\nwant    %s: ... %s", stdout, err, path, tc.want)
					}
					if strings.Contains(err.Error(), "hunter2") {
						t.Errorf("error = %v, want one that does not quote the value", err)
					}
					if got := e.server.Requests(); len(got) > 0 {
						t.Errorf("requests = %q, want none", got)
					}
				})
			}
		}
	}
}

// YAML reads ~ and null before a colon as a key that is null, and the
// decoder skips its line. The value may be the vmid that a template meant
// to write, so every command refuses it.
func TestManifestWithANullKey(t *testing.T) {
	for _, g := range guestTypes {
		valid := creatableDoc(g, "web", "")
		specLine := strings.Count(valid, "\n") + 1
		for _, tc := range []struct {
			name, doc string
			line      int
		}{
			{"top level", "~: 904\n" + valid, 1},
			{"metadata", strings.Replace(valid, "metadata:\n", "metadata:\n  null: 904\n", 1), 4},
			{"spec", valid + "  ~: 904\n", specLine},
			{"list in the spec", valid + "  networks:\n    - name: net0\n      bridge: vmbr0\n      ~: 904\n", specLine + 3},
			{"second document", creatableDoc(g, "db", "") + "---\n" + valid + "  ~: 904\n", 2 * specLine},
		} {
			for _, verb := range []string{"apply --dry-run=client", "apply", "diff", "delete"} {
				t.Run(g.arg+"/"+tc.name+"/"+verb, func(t *testing.T) {
					e := newNodesEnv(t, g.guest(903, "web", "stopped", 1, 512), g.guest(905, "db", "stopped", 1, 512))
					path := writeDocs(t, tc.doc)
					stdout, _, err := e.run(t, append(strings.Fields(verb), "-f", path)...)
					if err == nil {
						t.Fatalf("stdout = %q, want an error", stdout)
					}
					for _, want := range []string{path, fmt.Sprintf("line %d: a key is null", tc.line)} {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("error = %v\nwant    %s", err, want)
						}
					}
					// The temporary path can have these digits in it.
					if strings.Contains(strings.ReplaceAll(err.Error(), path, ""), "904") {
						t.Errorf("error = %v, want one that does not quote the value", err)
					}
					if got := e.server.Requests(); len(got) > 0 {
						t.Errorf("requests = %q, want none", got)
					}
				})
			}
		}
	}
}

// What get prints is a manifest that every command takes as it is.
func TestManifestCommandsTakeWhatGetPrints(t *testing.T) {
	for arg, doc := range map[string]string{"vm": fmt.Sprintf(manifestTemplate, 1, 512), "lxc": ctManifest} {
		for _, format := range []string{"yaml", "json"} {
			t.Run(arg+"/"+format, func(t *testing.T) {
				e := newEnv(t)
				seedTemplate(e)
				mustRun(t, e, "apply", "-f", writeDocs(t, doc))
				name := map[string]string{"vm": "e2e-vm", "lxc": "e2e-ct"}[arg]
				exported := mustRun(t, e, "get", arg, name, "-o", format)
				if !strings.Contains(exported, "status") {
					t.Fatalf("the export has no status:\n%s", exported)
				}

				path := writeDocs(t, exported)
				mustRun(t, e, "apply", "--dry-run=client", "-f", path)
				if stdout := mustRun(t, e, "diff", "-f", path); stdout != "" {
					t.Errorf("diff = %q, want none", stdout)
				}
				if stdout := mustRun(t, e, "delete", "-f", path); !strings.HasSuffix(stdout, "/"+name+" deleted\n") {
					t.Errorf("delete: stdout = %q", stdout)
				}
			})
		}
	}
}

// A vmid with no value, as a template leaves it when its variable is
// empty, is not a manifest without one: every command refuses it, where
// the name alone could mean another guest.
func TestManifestWithAnEmptyVMID(t *testing.T) {
	for _, g := range guestTypes {
		for name, doc := range map[string]string{
			"nothing": creatableDoc(g, "web", " "),
			"quotes":  creatableDoc(g, "web", `""`),
			"single":  creatableDoc(g, "web", "''"),
			"json":    fmt.Sprintf(`{"apiVersion": "pve.io/v1alpha1", "kind": %q, "metadata": {"name": "web"}, "spec": {"vmid": ""}}`, kindNames[g.arg]),
			"merge":   strings.Replace(creatableDoc(g, "web", ""), "spec:\n", "spec:\n  <<: {vmid: }\n", 1),
			"another": creatableDoc(g, "web", `""`) + "  startOnBoot: x\n",
			"tilde":   creatableDoc(g, "web", "~"),
			"null":    creatableDoc(g, "web", "null"),
			"alias":   strings.Replace(creatableDoc(g, "web", "*empty"), "spec:\n", "spec:\n  pool: &empty\n", 1),
		} {
			for _, verb := range []string{"apply --dry-run=client", "apply --dry-run=server", "apply", "diff", "delete"} {
				t.Run(g.arg+"/"+name+"/"+verb, func(t *testing.T) {
					e := newNodesEnv(t, g.guest(903, "web", "stopped", 1, 512))
					path := writeDocs(t, doc)
					words := strings.Fields(verb)
					stdout, stderr, err := e.run(t, append(words, "-f", path)...)
					if err == nil {
						t.Errorf("stdout = %q, want an error", stdout)
					}
					// apply reports each document on stderr, the others return the error.
					want := path + ": spec.vmid has no value; fill it in, or remove the line to " + words[0] + " by metadata.name alone"
					if got := fmt.Sprint(stderr, err); !strings.Contains(got, want) {
						t.Errorf("error = %s\nwant    %s", got, want)
					}
					if got := e.server.Requests(); len(got) > 0 {
						t.Errorf("requests = %q, want none", got)
					}
				})
			}
		}
	}
}

// setStdin makes the file at path the standard input of this test. pvectl
// holds on to the os.Stdin of its start, so that one is changed in place.
func setStdin(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	was := *os.Stdin
	*os.Stdin = *f
	t.Cleanup(func() {
		*os.Stdin = was
		_ = f.Close()
	})
}

// However the manifests are given, one with an empty vmid is refused: apply
// goes on with the others, diff stops there and delete does nothing.
func TestEmptyVMIDAmongOtherManifests(t *testing.T) {
	for _, g := range guestTypes {
		for _, empty := range []string{" ", `""`} {
			first, bad, last := creatableDoc(g, "db", "905"), creatableDoc(g, "web", empty), creatableDoc(g, "app", "907")
			for _, input := range []string{"documents", "directory", "stdin"} {
				for _, tc := range []struct {
					verb, stdout string
					code         int
				}{
					{"apply", g.id + "/db unchanged\n" + g.id + "/app unchanged\n", 1},
					{"apply --dry-run=server", g.id + "/db unchanged (server dry run)\n" + g.id + "/app unchanged (server dry run)\n", 1},
					{"diff", "", 2},
					{"delete", "", 0}, // the plain error, which exits with 1
				} {
					t.Run(strings.Join([]string{g.arg, empty, input, tc.verb}, "/"), func(t *testing.T) {
						e := newNodesEnv(t, g.guest(903, "web", "stopped", 1, 512), g.guest(905, "db", "stopped", 1, 512), g.guest(907, "app", "stopped", 1, 512))
						path := writeDocs(t, first, bad, last)
						source := path + "[1]"
						switch input {
						case "directory":
							path = t.TempDir()
							for name, doc := range map[string]string{"1.yaml": first, "2.yaml": bad, "3.yaml": last} {
								if err := os.WriteFile(filepath.Join(path, name), []byte(doc), 0600); err != nil {
									t.Fatal(err)
								}
							}
							source = filepath.Join(path, "2.yaml")
						case "stdin":
							setStdin(t, path)
							path, source = "-", "stdin[1]"
						}
						words := strings.Fields(tc.verb)
						stdout, stderr, err := e.run(t, append(words, "-f", path)...)
						if stdout != tc.stdout {
							t.Errorf("stdout = %q, want %q", stdout, tc.stdout)
						}
						want := source + ": spec.vmid has no value; fill it in, or remove the line to " + words[0] + " by metadata.name alone"
						if got := fmt.Sprint(stderr, err); !strings.Contains(got, want) {
							t.Errorf("error = %s\nwant    %s", got, want)
						}
						var exit *cmd.ExitError
						if errors.As(err, &exit) != (tc.code != 0) || exit != nil && exit.Code != tc.code {
							t.Errorf("error = %#v, want exit code %d", err, tc.code)
						}
						assertNoWrites(t, e)
					})
				}
			}
		}
	}
}

// Without the spec.vmid line, apply and diff still find the guest by name.
func TestManifestWithoutAVMIDMeansTheName(t *testing.T) {
	for _, g := range guestTypes {
		t.Run(g.arg, func(t *testing.T) {
			e := newNodesEnv(t, g.guest(903, "web", "stopped", 1, 512))
			path := writeDocs(t, creatableDoc(g, "web", "")+"  description: by name\n")
			mustRun(t, e, "apply", "--dry-run=client", "-f", path)
			if stdout := mustRun(t, e, "apply", "--dry-run=server", "-f", path); !strings.Contains(stdout, "/web configured") {
				t.Errorf("apply --dry-run=server: stdout = %q, want web configured", stdout)
			}
			if stdout, _, err := e.run(t, "diff", "-f", path); !strings.Contains(stdout, "by name") {
				t.Errorf("diff: stdout = %q, error = %v, want the description", stdout, err)
			}
			mustRun(t, e, "apply", "-f", path)
			if got := e.server.Guest(903).Config["description"]; !strings.Contains(fmt.Sprint(got), "by name") {
				t.Errorf("description of vmid 903 = %v, want it updated", got)
			}
		})
	}
}

// A guest whose manifest is refused can be deleted without it, on the
// cluster the command was for.
func TestRefusedDeleteManifestSaysHowToDeleteWithoutIt(t *testing.T) {
	for _, g := range guestTypes {
		for _, tc := range []struct{ name, doc, target string }{
			{"unknown field", guestDoc(g, "web", "") + "  vmdi: 904\n", g.arg},
			{"invalid value", guestDoc(g, "web", "99"), g.arg},
			{"unreadable vmid", guestDoc(g, "web", "abc"), g.arg},
			{"empty vmid", guestDoc(g, "web", "~"), g.arg},
			{"unknown key outside the spec", "vmid: 904\n" + guestDoc(g, "web", ""), "TYPE"},
			{"null key", guestDoc(g, "web", "") + "  ~: 904\n", "TYPE"},
		} {
			for _, flags := range [][]string{nil, {"--context", "e2e"}} {
				t.Run(strings.Join(append([]string{g.arg, tc.name}, flags...), "/"), func(t *testing.T) {
					e := newNodesEnv(t)
					_, _, err := e.run(t, append(flags, "delete", "-f", writeDocs(t, tc.doc))...)
					want := ": " + strings.Join(append([]string{"pvectl"}, append(flags, "delete", tc.target, "VMID")...), " ")
					if err == nil || !strings.HasSuffix(err.Error(), want) {
						t.Errorf("error = %v\nwant it to end in %q", err, want)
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
			"value in the key":  valid + "  " + secretBlocks[g.arg] + ": {passwordFrom:hunter2-secret}\n",
			"block is a string": valid + "  " + secretBlocks[g.arg] + ": hunter2-secret\n",
		}
		if g == lxcType {
			docs["url without a file"] = valid + "  osTemplate:\n    url: https://user:hunter2-secret@example.com/\n"
			docs["url as a volid"] = valid + "  osTemplate:\n    volid: https://user:hunter2-secret@example.com/a.tar\n"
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
