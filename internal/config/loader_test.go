package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Run("valid config file", func(t *testing.T) {
		path := writeTempConfig(t, `
apiVersion: v1
kind: Config
users:
  - name: admin@pam
    user:
      token: admin@pam!ci=secret
nodes:
  - name: prod
    node:
      server: https://pve.example.com:8006
contexts:
  - name: production
    context:
      user: admin@pam
      node: prod
current-context: production
`)
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if cfg.CurrentContext != "production" {
			t.Errorf("CurrentContext = %q, want %q", cfg.CurrentContext, "production")
		}
		if got := cfg.GetUser("admin@pam"); got == nil || got.User.Token == "" {
			t.Errorf("GetUser(admin@pam) = %+v, want token set", got)
		}
		if got := cfg.GetNode("prod"); got == nil || got.Node.Server != "https://pve.example.com:8006" {
			t.Errorf("GetNode(prod) = %+v, want server set", got)
		}
	})

	t.Run("missing file returns empty config", func(t *testing.T) {
		cfg, err := Load(filepath.Join(t.TempDir(), "nonexistent"))
		if err != nil {
			t.Fatalf("Load() error = %v, want nil", err)
		}
		if cfg.APIVersion != "v1" || cfg.Kind != "Config" {
			t.Errorf("empty config = %+v, want defaults", cfg)
		}
	})

	t.Run("malformed yaml returns error", func(t *testing.T) {
		path := writeTempConfig(t, "{{ not yaml")
		if _, err := Load(path); err == nil {
			t.Fatal("Load() error = nil, want parse error")
		}
	})
}

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

// Save through a symlink replaces the link's target and keeps the link,
// so a config kept in a dotfiles repository stays linked.
func TestSaveFollowsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real", "config")
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("apiVersion: v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config")
	if err := os.Symlink(filepath.Join("real", "config"), link); err != nil {
		t.Fatal(err)
	}

	cfg := NewConfig()
	cfg.CurrentContext = "through-the-link"
	if err := Save(cfg, link); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	st, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced by a regular file")
	}
	got, err := Load(target)
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentContext != "through-the-link" {
		t.Errorf("target not updated: %+v", got)
	}
	tst, _ := os.Stat(target)
	if tst.Mode().Perm() != 0600 {
		t.Errorf("target mode = %o, want 600", tst.Mode().Perm())
	}
}

// A failure before the rename leaves the old file whole and no
// temporary file behind.
func TestSaveFailureKeepsOriginal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	const original = "apiVersion: v1\nkind: Config\ncurrent-context: old\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	orig := syncFile
	t.Cleanup(func() { syncFile = orig })
	syncFile = func(*os.File) error { return errors.New("disk full") }

	cfg := NewConfig()
	cfg.CurrentContext = "new"
	if err := Save(cfg, path); err == nil {
		t.Fatal("expected an error")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Errorf("original changed:\n%s", data)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("leftover files: %v", names)
	}
}

// Save rewrites only what changed (#93): comments, keys pvectl does not
// know, key order and indentation stay as the person wrote them.
func TestSaveKeepsCommentsUnknownKeysAndOrder(t *testing.T) {
	const original = `# my clusters
kind: Config
apiVersion: v1
contexts:
  # the one I use most
  - name: home
    context:
      node: home
      user: home # same name on purpose
nodes:
  - name: home
    node:
      server: https://home.example.com:8006
      port: 8006
users:
  - name: home
    user:
      username: root@pam
      password: hunter2
current-context: home
preferences:
  colors: true
`
	path := writeTempConfig(t, original)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.GetUser("home").User = User{Token: "root@pam!ci=secret"}
	cfg.Nodes = append(cfg.Nodes, NamedNode{Name: "lab", Node: Node{Server: "https://lab.example.com:8006"}})
	cfg.Users = append(cfg.Users, NamedUser{Name: "lab", User: User{Token: "root@pam!lab=secret"}})
	cfg.Contexts = append(cfg.Contexts, NamedContext{Name: "lab", Context: Context{User: "lab", Node: "lab"}})
	cfg.CurrentContext = "lab"
	if err := Save(cfg, path); err != nil {
		t.Fatalf("Save() error = %v", err)
	}

	const want = `# my clusters
kind: Config
apiVersion: v1
contexts:
  # the one I use most
  - name: home
    context:
      node: home
      user: home # same name on purpose
  - name: lab
    context:
      user: lab
      node: lab
nodes:
  - name: home
    node:
      server: https://home.example.com:8006
      port: 8006
  - name: lab
    node:
      server: https://lab.example.com:8006
users:
  - name: home
    user:
      token: root@pam!ci=secret
  - name: lab
    user:
      token: root@pam!lab=secret
current-context: lab
preferences:
  colors: true
`
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Errorf("saved file:\n%s\nwant:\n%s", data, want)
	}
}

// Entries removed from the config are removed from the file, and a
// known key the struct leaves out is dropped unless it says the zero
// value anyway.
func TestSaveRemovesDroppedEntries(t *testing.T) {
	const original = `apiVersion: v1
kind: Config
users:
  - name: a
    user:
      token: a@pam!x=y
  - name: b # going away
    user:
      token: b@pam!x=y
nodes:
  - name: n
    node:
      server: https://h:8006
      insecureSkipTLSVerify: false
contexts: []
current-context: ""
`
	path := writeTempConfig(t, original)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Users = cfg.Users[:1]
	if err := Save(cfg, path); err != nil {
		t.Fatal(err)
	}
	const want = `apiVersion: v1
kind: Config
users:
  - name: a
    user:
      token: a@pam!x=y
nodes:
  - name: n
    node:
      server: https://h:8006
      insecureSkipTLSVerify: false
contexts: []
current-context: ""
`
	data, _ := os.ReadFile(path)
	if string(data) != want {
		t.Errorf("saved file:\n%s\nwant:\n%s", data, want)
	}
}

// A file holding only comments gets the config below them.
func TestSaveKeepsCommentOnlyFile(t *testing.T) {
	path := writeTempConfig(t, "# written by hand\n")
	cfg := NewConfig()
	cfg.CurrentContext = "x"
	if err := Save(cfg, path); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), "# written by hand\n") || !strings.Contains(string(data), "current-context: x") {
		t.Errorf("saved file:\n%s", data)
	}
}

// Save narrows an existing file to 0600: the file holds API tokens, and
// os.WriteFile alone keeps whatever mode the file already had.
func TestSaveTightensExistingMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte("apiVersion: v1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Save(NewConfig(), path); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != 0600 {
		t.Errorf("mode = %o, want 600", got)
	}
}

// The file holds credentials, so an error about it says where to look
// and never what is written there (#147).
func TestParseErrorsHideValues(t *testing.T) {
	const secret = "SECRETxyz"
	const head = "apiVersion: v1\nkind: Config\nusers:\n  - name: a\n"
	for name, tt := range map[string]struct{ file, mention string }{
		"unquoted value starting with *": {head + "    user:\n      token: *SECRETxyz\n", "starts with *"},
		"text where a mapping belongs":   {head + "    user: SECRETxyz\n", "line 5"},
		"list where text belongs":        {head + "    user:\n      token: [SECRETxyz]\n", "line 6"},
		"duplicate key":                  {head + "SECRETxyz: 1\nSECRETxyz: 2\n", "line 6"},
		"value that does not fit a tag":  {head + "    user:\n      token: !!int SECRETxyz\n", "tag"},
		"no line, missing comma":         {`{"apiVersion": "SECRETxyz" "kind": "Config"}`, "did not find expected ',' or '}'"},
		"no line, two keys on one line":  {"apiVersion: SECRETxyz kind: Config\n", "mapping values are not allowed in this context"},
		"no line, Shift_JIS":             {"# \x90\xdd\x92\xe8 SECRETxyz\n" + head, "invalid leading UTF-8 octet"},
		"no line, not base64":            {head + "    user:\n      token: !!binary SECRETxyz\n", "invalid base64 data"},
		"no line, key that is a list":    {head + "    ? [SECRETxyz]\n    : 1\n", ""},
		"unclosed quote":                 {head + "    user:\n      token: \"SECRETxyz\n", "line 6"},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeTempConfig(t, tt.file)
			_, loadErr := Load(path)
			saveErr := Save(NewConfig(), path)
			for op, err := range map[string]error{"Load": loadErr, "Save": saveErr} {
				if err == nil {
					t.Fatalf("%s() error = nil", op)
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("%s() error shows the value: %v", op, err)
				}
				if !strings.Contains(err.Error(), tt.mention) {
					t.Errorf("%s() error does not mention %q: %v", op, tt.mention, err)
				}
			}
		})
	}
}
