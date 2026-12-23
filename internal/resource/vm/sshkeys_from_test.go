package vm

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/cyokozai/pvectl/internal/resource"
	"github.com/cyokozai/pvectl/internal/runtime"
)

// Fake public keys: made up for the tests, never read from ~/.ssh.
// fileKeyA is the key seededFake() holds live for web-server.
const (
	fileKeyA = "ssh-ed25519 AAAA test@example"
	fileKeyB = "ssh-ed25519 AAAAFAKEKEYB other@example"
)

// keyFileManifest is existingVMManifest with its inline sshKeys
// replaced by sshKeysFrom pointing at file.
func keyFileManifest(file string) string {
	return strings.Replace(existingVMManifest,
		"    sshKeys:\n      - ssh-ed25519 AAAA test@example\n",
		"    sshKeysFrom:\n      file: "+file+"\n", 1)
}

func writeKeyFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// manifestIn is manifest() as if the document had been read from a
// file in dir.
func manifestIn(t *testing.T, dir, doc string) *runtime.Unstructured {
	t.Helper()
	obj := manifest(t, doc)
	obj.Dir = dir
	return obj
}

func TestSSHKeysFromCreate(t *testing.T) {
	dir := t.TempDir()
	writeKeyFile(t, dir, "id.pub", "# my keys\n"+fileKeyA+"\n\n"+fileKeyB+"\n")
	doc := strings.Replace(newVMManifest, "  disks:",
		"  cloudInit:\n    sshKeysFrom:\n      file: id.pub\n  disks:", 1)

	f := seededFake()
	if _, err := NewHandler().Apply(context.Background(), f, manifestIn(t, dir, doc), resource.ApplyOptions{}); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	want := url.PathEscape(fileKeyA + "\n" + fileKeyB)
	if got := f.Creates[0].Params["sshkeys"]; got != want {
		t.Errorf("sshkeys = %#v, want both keys from the file (comments and blank lines skipped)", got)
	}
}

// TestSSHKeysFromRelativeToManifest: a relative path is anchored at the
// manifest's directory, not at where pvectl runs.
func TestSSHKeysFromRelativeToManifest(t *testing.T) {
	manifestDir := t.TempDir()
	writeKeyFile(t, manifestDir, "id.pub", fileKeyA+"\n")
	cwd := t.TempDir()
	writeKeyFile(t, cwd, "id.pub", fileKeyB+"\n")
	t.Chdir(cwd)

	res, err := NewHandler().Diff(context.Background(), seededFake(), manifestIn(t, manifestDir, keyFileManifest("id.pub")))
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	if !res.Empty() {
		t.Errorf("Diff = %+v, want empty: the file next to the manifest holds the live key", res.Entries)
	}

	// With no manifest directory (stdin), the working directory is the base.
	res, err = NewHandler().Diff(context.Background(), seededFake(), manifestIn(t, "", keyFileManifest("id.pub")))
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	if res.Empty() {
		t.Error("Diff is empty, want the working directory's different key to show")
	}
}

func TestSSHKeysFromHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeKeyFile(t, home, "id.pub", fileKeyA+"\n")
	res, err := NewHandler().Diff(context.Background(), seededFake(), manifestIn(t, t.TempDir(), keyFileManifest("~/id.pub")))
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	if !res.Empty() {
		t.Errorf("Diff = %+v, want empty", res.Entries)
	}
}

func TestSSHKeysFromDiffAndUpdate(t *testing.T) {
	dir := t.TempDir()

	t.Run("same key as live is no change", func(t *testing.T) {
		writeKeyFile(t, dir, "id.pub", fileKeyA+"\n")
		f := seededFake()
		res, err := NewHandler().Apply(context.Background(), f, manifestIn(t, dir, keyFileManifest("id.pub")), resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionUnchanged || len(f.Updates) != 0 {
			t.Errorf("Action = %v, Updates = %+v; want unchanged and no write", res.Action, f.Updates)
		}
	})

	t.Run("another key is a diff and is written", func(t *testing.T) {
		writeKeyFile(t, dir, "id.pub", fileKeyB+"\n")
		doc := manifestIn(t, dir, keyFileManifest("id.pub"))

		d, err := NewHandler().Diff(context.Background(), seededFake(), doc)
		if err != nil {
			t.Fatalf("Diff() error = %v", err)
		}
		if len(d.Entries) != 1 || d.Entries[0].Key != "sshkeys" {
			t.Fatalf("Diff = %+v, want one sshkeys entry", d.Entries)
		}

		f := seededFake()
		res, err := NewHandler().Apply(context.Background(), f, doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionConfigured || len(f.Updates) != 1 {
			t.Fatalf("Action = %v, Updates = %+v", res.Action, f.Updates)
		}
		if got := f.Updates[0].Params["sshkeys"]; got != url.PathEscape(fileKeyB) {
			t.Errorf("sshkeys = %#v, want the file's key", got)
		}
	})
}

// TestSSHKeysFromRoundTrip: what get -o yaml prints (the live keys,
// as sshKeys) and a manifest that reads the same keys from a file
// are the same desired state, in both directions.
func TestSSHKeysFromRoundTrip(t *testing.T) {
	dir := t.TempDir()
	writeKeyFile(t, dir, "id.pub", fileKeyA+"\n")
	f := seededFake()

	obj, err := NewHandler().Get(context.Background(), f, "web-server", resource.ReadOptions{})
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	out, err := yaml.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "sshKeys:") || strings.Contains(string(out), "sshKeysFrom") {
		t.Fatalf("get -o yaml must print sshKeys and never sshKeysFrom:\n%s", out)
	}

	// get -o yaml → apply: unchanged.
	res, err := NewHandler().Apply(context.Background(), f, manifestIn(t, dir, string(out)), resource.ApplyOptions{})
	if err != nil || res.Action != resource.ActionUnchanged {
		t.Fatalf("apply(get output) = %+v, %v; want unchanged", res, err)
	}
	// sshKeysFrom → diff: empty, so the file form and the inline form agree.
	d, err := NewHandler().Diff(context.Background(), f, manifestIn(t, dir, keyFileManifest("id.pub")))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := d.Render(&buf); err != nil {
		t.Fatal(err)
	}
	if !d.Empty() {
		t.Errorf("diff of the file form is not empty:\n%s", buf.String())
	}
}

func TestSSHKeysFromErrors(t *testing.T) {
	dir := t.TempDir()

	t.Run("both sshKeys and sshKeysFrom", func(t *testing.T) {
		writeKeyFile(t, dir, "id.pub", fileKeyA+"\n")
		doc := strings.Replace(existingVMManifest, "    ipConfig:",
			"    sshKeysFrom:\n      file: id.pub\n    ipConfig:", 1)
		_, err := NewHandler().Apply(context.Background(), seededFake(), manifestIn(t, dir, doc), resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "sshKeys and spec.cloudInit.sshKeysFrom are both set") {
			t.Fatalf("Apply() error = %v", err)
		}
	})

	t.Run("empty file name", func(t *testing.T) {
		_, err := NewHandler().Apply(context.Background(), seededFake(), manifestIn(t, dir, keyFileManifest(`""`)), resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "sshKeysFrom.file") {
			t.Fatalf("Apply() error = %v", err)
		}
	})

	t.Run("missing file fails a real apply and a diff", func(t *testing.T) {
		doc := manifestIn(t, dir, keyFileManifest("nope.pub"))
		f := seededFake()
		if _, err := NewHandler().Apply(context.Background(), f, doc, resource.ApplyOptions{}); err == nil ||
			!strings.Contains(err.Error(), "sshKeysFrom.file") {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Updates) != 0 || len(f.Creates) != 0 {
			t.Error("wrote without the keys")
		}
		if _, err := NewHandler().Diff(context.Background(), f, doc); err == nil {
			t.Error("Diff() error = nil, want the unreadable file reported")
		}
	})

	t.Run("missing file only warns on a client dry run", func(t *testing.T) {
		res, err := NewHandler().Apply(context.Background(), seededFake(),
			manifestIn(t, dir, keyFileManifest("nope.pub")), resource.ApplyOptions{DryRun: resource.DryRunClient})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionValidated || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "sshKeysFrom") {
			t.Errorf("result = %+v", res)
		}
	})

	t.Run("a file with no key", func(t *testing.T) {
		writeKeyFile(t, dir, "empty.pub", "# nothing here\n\n")
		_, err := NewHandler().Diff(context.Background(), seededFake(), manifestIn(t, dir, keyFileManifest("empty.pub")))
		if err == nil || !strings.Contains(err.Error(), "holds no key") {
			t.Fatalf("Diff() error = %v", err)
		}
	})

	t.Run("a private key is refused", func(t *testing.T) {
		writeKeyFile(t, dir, "id", "-----BEGIN OPENSSH PRIVATE KEY-----\nFAKE\n-----END OPENSSH PRIVATE KEY-----\n")
		f := seededFake()
		_, err := NewHandler().Apply(context.Background(), f, manifestIn(t, dir, keyFileManifest("id")), resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "private key") {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(f.Updates) != 0 {
			t.Error("sent a private key")
		}
	})

	t.Run("raw may not carry sshkeys either", func(t *testing.T) {
		writeKeyFile(t, dir, "id.pub", fileKeyA+"\n")
		doc := keyFileManifest("id.pub") + "  raw:\n    sshkeys: x\n"
		_, err := NewHandler().Apply(context.Background(), seededFake(), manifestIn(t, dir, doc), resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "sshkeys") {
			t.Fatalf("Apply() error = %v, want the raw collision with sshKeysFrom reported", err)
		}
	})
}
