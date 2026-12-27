package e2e

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// newClustersEnv has two clusters in one config. The env is the current
// context's; the other cluster is the context named other.
func newClustersEnv(t *testing.T, other string, here, there []pvefake.Guest) (*env, *pvefake.Server) {
	t.Helper()
	e, o := newNodesEnv(t, here...), newNodesEnv(t, there...)
	config := fmt.Sprintf(`
apiVersion: v1
kind: Config
users:
  - name: ci@pam
    user: { token: %s }
nodes:
  - name: here
    node: { server: %s }
  - name: there
    node: { server: %s }
contexts:
  - name: here
    context: { user: ci@pam, node: here }
  - name: %q
    context: { user: ci@pam, node: there }
current-context: here
`, token, e.server.URL(), o.server.URL(), other)
	if err := os.WriteFile(e.configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	return e, o.server
}

// A command run with --context or --config suggests commands for the same
// cluster. The current context has a guest with the same vmid.
func TestSuggestedCommandStaysOnTheCluster(t *testing.T) {
	for _, g := range guestTypes {
		manifest := writeGuestManifest(t, kindNames[g.arg], "902")
		cases := []struct {
			name   string
			status string
			args   []string
		}{
			{"a number that is a name", "stopped", []string{"delete", g.arg, "902"}},
			{"an ambiguous name", "stopped", []string{"delete", g.arg, "twin"}},
			{"the other kind", "stopped", []string{"start", otherKind(g).arg, "950"}},
			{"stop before delete", "running", []string{"delete", g.arg, "950"}},
			{"stop before delete -f", "running", []string{"delete", "-f", manifest}},
		}
		if g == lxcType {
			cases = append(cases, struct {
				name   string
				status string
				args   []string
			}{"stop before migrate", "running", []string{"migrate", "lxc", "950", "--to", "pve2"}})
		}
		for _, tc := range cases {
			for _, flags := range []string{"context", "config"} {
				t.Run(g.arg+"/"+tc.name+"/--"+flags, func(t *testing.T) {
					e, there := newClustersEnv(t, "ctxb",
						[]pvefake.Guest{g.guest(950, "prod-db", tc.status, 1, 512), g.guest(951, "prod-web", tc.status, 1, 512)},
						[]pvefake.Guest{g.guest(950, "902", tc.status, 1, 512),
							g.guest(951, "twin", tc.status, 1, 512), g.guest(952, "twin", tc.status, 1, 512)})
					global := []string{"--context", "ctxb"}
					if flags == "config" {
						global = []string{"--config", copyConfig(t, e, "current-context: here", "current-context: ctxb")}
					}
					_, _, err := e.run(t, append(global, tc.args...)...)
					runHint(t, e, err)
					if got := e.server.Requests(); len(got) > 0 {
						t.Errorf("the current context's cluster was reached: %q", got)
					}
					if !wrote(there) {
						t.Errorf("the suggested command changed nothing: %q", there.Requests())
					}
				})
			}
		}
	}
}

// copyConfig writes the env's config, with one replacement, to a path
// that a shell splits unless it is quoted.
func copyConfig(t *testing.T, e *env, old, replacement string) string {
	t.Helper()
	data, err := os.ReadFile(e.configPath)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "bob's config")
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), old, replacement, 1)), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func wrote(s *pvefake.Server) bool {
	for _, r := range s.Requests() {
		if !strings.HasPrefix(r, "GET ") {
			return true
		}
	}
	return false
}

// Only the flags the user gave are repeated, and quoted where a shell
// needs it.
func TestSuggestedCommandRepeatsTheGivenFlags(t *testing.T) {
	for _, tc := range []struct{ context, want string }{
		{"ctxb", "pvectl --context ctxb exec vm 950 -- COMMAND"},
		{"home lab", "pvectl --context 'home lab' exec vm 950 -- COMMAND"},
		{"$(id)", "pvectl --context '$(id)' exec vm 950 -- COMMAND"},
		{"bob's", `pvectl --context 'bob'\''s' exec vm 950 -- COMMAND`},
	} {
		t.Run(tc.context, func(t *testing.T) {
			e, _ := newClustersEnv(t, tc.context, nil, []pvefake.Guest{vmType.guest(950, "902", "running", 1, 512)})
			_, _, err := e.run(t, "--context", tc.context, "exec", "vm", "902", "--", "true")
			if err == nil || !strings.HasSuffix(err.Error(), "; use: "+tc.want) {
				t.Errorf("error = %v\nwant it to end in %s", err, tc.want)
			}
			t.Setenv("PVECTL_CONTEXT", tc.context)
			_, _, err = e.run(t, "exec", "vm", "902", "--", "true")
			if err == nil || !strings.HasSuffix(err.Error(), "; use: pvectl exec vm 950 -- COMMAND") {
				t.Errorf("with PVECTL_CONTEXT: error = %v, want no flag in the command", err)
			}
		})
	}
	t.Run("both", func(t *testing.T) {
		e, _ := newClustersEnv(t, "ctxb", nil, []pvefake.Guest{vmType.guest(950, "902", "running", 1, 512)})
		path := copyConfig(t, e, "", "")
		_, _, err := e.run(t, "delete", "vm", "902", "--context=ctxb", "--config="+path)
		want := "; use: pvectl --config '" + strings.ReplaceAll(path, "'", `'\''`) + "' --context ctxb delete vm 950"
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("error = %v\nwant it to end in %s", err, want)
		}
	})
}

// apply points to migrate when a container is on another node than its
// manifest says.
func TestApplySuggestsMigrateOnTheCluster(t *testing.T) {
	e, there := newClustersEnv(t, "ctxb",
		[]pvefake.Guest{lxcType.guest(950, "prod-db", "stopped", 1, 512)},
		[]pvefake.Guest{lxcType.guest(950, "box", "stopped", 1, 512)})
	path := writeDocs(t, strings.Replace(guestDoc(lxcType, "box", ""), "pve1", "pve2", 1))
	_, stderr, err := e.run(t, "--context", "ctxb", "apply", "-f", path)
	if want := "(pvectl --context ctxb migrate lxc 950 --to pve2)"; err == nil || !strings.Contains(stderr, want) {
		t.Fatalf("stderr = %q, error = %v, want %s", stderr, err, want)
	}
	runHint(t, e, errors.New(stderr))
	if got := e.server.Requests(); len(got) > 0 {
		t.Errorf("the current context's cluster was reached: %q", got)
	}
	if got := there.Guest(950).Node; got != "pve2" {
		t.Errorf("vmid 950 is on %s, want pve2", got)
	}
}
