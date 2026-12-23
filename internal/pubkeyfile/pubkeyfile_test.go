package pubkeyfile

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRead(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "one.pub", "ssh-ed25519 AAAAFAKE a@example\n")
	write(t, dir, "many.pub", "# comment\r\nssh-ed25519 AAAAFAKE a@example\r\n\r\n  ssh-rsa BBBBFAKE b@example  \n")

	got, err := Read("one.pub", dir)
	if err != nil || !reflect.DeepEqual(got, []string{"ssh-ed25519 AAAAFAKE a@example"}) {
		t.Errorf("Read(one) = %q, %v", got, err)
	}
	got, err = Read(filepath.Join(dir, "many.pub"), "/elsewhere")
	want := []string{"ssh-ed25519 AAAAFAKE a@example", "ssh-rsa BBBBFAKE b@example"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Read(many, absolute) = %q, %v; want %q", got, err, want)
	}
}

func TestReadErrors(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "empty.pub", "\n# only a comment\n")
	write(t, dir, "id", "-----BEGIN OPENSSH PRIVATE KEY-----\nFAKE\n")

	if _, err := Read("missing.pub", dir); !errors.Is(err, ErrUnreadable) {
		t.Errorf("missing file error = %v, want ErrUnreadable", err)
	}
	if _, err := Read("empty.pub", dir); !errors.Is(err, ErrUnreadable) {
		t.Errorf("empty file error = %v, want ErrUnreadable", err)
	}
	_, err := Read("id", dir)
	if err == nil || errors.Is(err, ErrUnreadable) || !strings.Contains(err.Error(), "private key") {
		t.Errorf("private key error = %v, want a refusal that is not ErrUnreadable", err)
	}
}

func TestResolve(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cwd := t.TempDir()
	t.Chdir(cwd)
	wantCwd, err := filepath.Abs("k.pub")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ path, base, want string }{
		{"~/k.pub", "/m", filepath.Join(home, "k.pub")},
		{"/abs/k.pub", "/m", "/abs/k.pub"},
		{"k.pub", "/m", "/m/k.pub"},
		{"../k.pub", "/m/sub", "/m/k.pub"},
		{"k.pub", "", wantCwd},
	} {
		got, err := Resolve(tc.path, tc.base)
		if err != nil || got != tc.want {
			t.Errorf("Resolve(%q, %q) = %q, %v; want %q", tc.path, tc.base, got, err, tc.want)
		}
	}
}

func TestValidate(t *testing.T) {
	if err := Validate("k.pub"); err != nil {
		t.Errorf("Validate(k.pub) = %v", err)
	}
	for _, bad := range []string{"", "  "} {
		if err := Validate(bad); err == nil {
			t.Errorf("Validate(%q) = nil, want an error", bad)
		}
	}
}
