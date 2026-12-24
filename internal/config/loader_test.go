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

func TestUnkeptContent(t *testing.T) {
	plain := "apiVersion: v1\nkind: Config\nusers:\n  - name: a\n    user:\n      token: a@pam!x=y\n" +
		"nodes:\n  - name: n\n    node:\n      server: https://h:8006\n      insecureSkipTLSVerify: false\n" +
		"contexts:\n  - name: c\n    context:\n      user: a\n      node: n\ncurrent-context: c\n"
	cases := []struct {
		name string
		data string
		want bool
	}{
		{"plain", plain, false},
		{"empty", "", false},
		{"head comment", "# mine\n" + plain, true},
		{"line comment", strings.Replace(plain, "kind: Config", "kind: Config # here", 1), true},
		{"unknown top-level key", plain + "preferences: {}\n", true},
		{"unknown nested key", strings.Replace(plain, "      server:", "      port: 8006\n      server:", 1), true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := UnkeptContent([]byte(c.data))
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("UnkeptContent = %v, want %v", got, c.want)
			}
		})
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
