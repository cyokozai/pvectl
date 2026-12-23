package lxc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
)

// rootKeyFile is a spec.root that reads its keys from a file. The keys
// in the files below are made up for the tests.
const rootKeyFile = "  root:\n    sshKeysFrom:\n      file: id.pub\n"

func TestApplyRootSSHKeysFrom(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "id.pub"),
		[]byte("# keys\nssh-ed25519 AAAAFAKEA a@example\nssh-ed25519 AAAAFAKEB b@example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T, f *apitest.Fake, doc string, mode resource.DryRunMode) (*resource.ApplyResult, error) {
		t.Helper()
		obj := manifest(t, doc)
		obj.Dir = dir
		return NewHandler().Apply(context.Background(), f, obj, resource.ApplyOptions{DryRun: mode})
	}

	t.Run("create sends the keys from the file, relative to the manifest", func(t *testing.T) {
		f := templateFake()
		obj := manifest(t, newCT(volidForm+rootKeyFile))
		obj.Dir = dir
		if _, err := NewHandler().Apply(context.Background(), f, obj, resource.ApplyOptions{}); err != nil {
			t.Fatal(err)
		}
		want := "ssh-ed25519 AAAAFAKEA a@example\nssh-ed25519 AAAAFAKEB b@example"
		if p := f.LxcCreates[0].Params; p["ssh-public-keys"] != want {
			t.Errorf("ssh-public-keys = %#v, want %q", p["ssh-public-keys"], want)
		}
	})

	t.Run("both sshKeys and sshKeysFrom", func(t *testing.T) {
		doc := newCT(volidForm + rootKeyFile + "    sshKeys: [ssh-ed25519 AAAA a@example]\n")
		if _, err := run(t, nil, doc, resource.DryRunClient); err == nil || !strings.Contains(err.Error(), "both set") {
			t.Errorf("error = %v", err)
		}
	})

	t.Run("a missing file warns on a client dry run and fails a create", func(t *testing.T) {
		doc := newCT(volidForm + strings.Replace(rootKeyFile, "id.pub", "nope.pub", 1))
		res, err := run(t, nil, doc, resource.DryRunClient)
		if err != nil {
			t.Fatal(err)
		}
		if res.Action != resource.ActionValidated || !strings.Contains(strings.Join(res.Warnings, "\n"), "sshKeysFrom") {
			t.Errorf("result = %+v", res)
		}
		f := templateFake()
		obj := manifest(t, doc)
		obj.Dir = dir
		if _, err := NewHandler().Apply(context.Background(), f, obj, resource.ApplyOptions{}); err == nil ||
			!strings.Contains(err.Error(), "spec.root.sshKeysFrom.file") {
			t.Errorf("error = %v", err)
		}
		if len(f.LxcCreates) != 0 {
			t.Error("created without the keys")
		}
	})

	t.Run("update never reads the file", func(t *testing.T) {
		f := seededFake()
		doc := existing(2, "8G") + strings.Replace(rootKeyFile, "id.pub", "nope.pub", 1)
		res, err := run(t, f, doc, resource.DryRunNone)
		if err != nil {
			t.Fatalf("apply(update) error = %v; the key file must not be needed after create", err)
		}
		if res.Action != resource.ActionUnchanged || !strings.Contains(strings.Join(res.Warnings, "\n"), "sshKeysFrom") {
			t.Errorf("result = %+v", res)
		}
	})
}
