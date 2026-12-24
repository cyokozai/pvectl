package e2e

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestSSHKeysFromFile walks spec.cloudInit.sshKeysFrom through the real
// stack: the keys come from a file next to the manifest, create /
// diff / apply agree with each other, get -o yaml prints them back as
// sshKeys, and a change in the file shows up as a diff.
func TestSSHKeysFromFile(t *testing.T) {
	const (
		keyA = "ssh-ed25519 AAAA+FAKE/KEYA= e2e@example.test"
		keyB = "ssh-ed25519 AAAA+FAKE/KEYB= e2e@example.test"
	)
	e := newEnv(t)

	dir := t.TempDir()
	keyFile := filepath.Join(dir, "id.pub")
	manifestPath := filepath.Join(dir, "vm.yaml")
	if err := os.WriteFile(keyFile, []byte(keyA+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(manifestTemplate, "  networks:",
		"  cloudInit:\n    sshKeysFrom:\n      file: id.pub\n  networks:", 1)
	if err := os.WriteFile(manifestPath, []byte(strings.NewReplacer("%d", "2").Replace(doc)), 0o600); err != nil {
		t.Fatal(err)
	}
	// The relative path must be read next to the manifest, wherever pvectl runs.
	t.Chdir(t.TempDir())

	stdout, stderr, err := e.run(t, "apply", "-f", manifestPath)
	if err != nil || !strings.Contains(stdout, "virtualmachine/e2e-vm created") {
		t.Fatalf("apply(create): %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	if g := e.server.Guest(200); g == nil || g.Config["sshkeys"] != pveEscape(keyA) {
		t.Fatalf("created guest = %+v, want sshkeys from the file", g)
	}

	if _, stderr, err = e.run(t, "diff", "-f", manifestPath); err != nil {
		t.Fatalf("diff(unchanged): %v\nstderr: %s", err, stderr)
	}
	stdout, stderr, err = e.run(t, "apply", "-f", manifestPath)
	if err != nil || !strings.Contains(stdout, "virtualmachine/e2e-vm unchanged") {
		t.Fatalf("apply(unchanged): %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}

	// get -o yaml carries the keys inline, never the file reference, and applies unchanged.
	exported, stderr, err := e.run(t, "get", "vm", "e2e-vm", "-o", "yaml")
	if err != nil {
		t.Fatalf("get -o yaml: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(exported, keyA) || strings.Contains(exported, "sshKeysFrom") {
		t.Fatalf("export should carry the key as sshKeys and no sshKeysFrom:\n%s", exported)
	}
	stdout, stderr, err = e.run(t, "apply", "-f", writeFile(t, "export.yaml", exported))
	if err != nil || !strings.Contains(stdout, "virtualmachine/e2e-vm unchanged") {
		t.Fatalf("apply(export): %v\nstdout: %s\nstderr: %s\nexport:\n%s", err, stdout, stderr, exported)
	}

	// A new key in the file is a diff, and apply writes it.
	if err := os.WriteFile(keyFile, []byte(keyB+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if stdout, _, err = e.run(t, "diff", "-f", manifestPath); err == nil || !strings.Contains(stdout, "sshkeys") {
		t.Fatalf("diff(new key): err = %v, stdout = %q; want exit 1 naming sshkeys", err, stdout)
	}
	stdout, stderr, err = e.run(t, "apply", "-f", manifestPath)
	if err != nil || !strings.Contains(stdout, "virtualmachine/e2e-vm configured") {
		t.Fatalf("apply(new key): %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	if g := e.server.Guest(200); g.Config["sshkeys"] != pveEscape(keyB) {
		t.Errorf("sshkeys after apply = %#v, want the new key", g.Config["sshkeys"])
	}
}

// pveEscape spells a key without "!*'()" the way Proxmox VE stores it.
func pveEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}
