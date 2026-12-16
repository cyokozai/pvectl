package cmd

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/printer"
	"github.com/cyokozai/pvectl/internal/resource"
	"github.com/cyokozai/pvectl/internal/runtime"
)

// readOnlyHandler stands in for a kind that exists whether or not a
// manifest declares it (a node): it implements resource.Handler and
// neither resource.Applier nor resource.Deleter.
type readOnlyHandler struct{}

func (readOnlyHandler) GVK() runtime.GVK {
	return runtime.GVK{Group: "pve.io", Version: "v1alpha1", Kind: "Node"}
}
func (readOnlyHandler) Aliases() []string             { return []string{"node", "nodes"} }
func (readOnlyHandler) Columns(bool) []printer.Column { return nil }
func (readOnlyHandler) Get(context.Context, api.Client, string, resource.ReadOptions) (printer.Object, error) {
	return nil, nil
}
func (readOnlyHandler) List(context.Context, api.Client, resource.ReadOptions) ([]printer.Object, error) {
	return nil, nil
}
func (readOnlyHandler) Describe(context.Context, api.Client, string, io.Writer) error { return nil }

const nodeDoc = `apiVersion: pve.io/v1alpha1
kind: Node
metadata:
  name: pve1
`

func readOnlyRegistry() *resource.Registry {
	reg := resource.NewRegistry()
	reg.Register(readOnlyHandler{})
	return reg
}

func TestApplyRejectsKindWithoutApplier(t *testing.T) {
	e := newEnv(t)
	path := writeManifest(t, nodeDoc)

	err := e.runWith(t, readOnlyRegistry(), "apply", "-f", path)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 1 {
		t.Fatalf("apply error = %v, want ExitError code 1", err)
	}
	if !strings.Contains(e.stderr.String(), "resource type Node does not support apply") {
		t.Errorf("stderr = %q, want a \"does not support apply\" message", e.stderr.String())
	}
}

func TestDiffRejectsKindWithoutApplier(t *testing.T) {
	e := newEnv(t)
	path := writeManifest(t, nodeDoc)

	err := e.runWith(t, readOnlyRegistry(), "diff", "-f", path)
	var exitErr *ExitError
	if !errors.As(err, &exitErr) || exitErr.Code != 2 {
		t.Fatalf("diff error = %v, want ExitError code 2", err)
	}
	if !strings.Contains(err.Error(), "resource type Node does not support diff") {
		t.Errorf("error = %v, want a \"does not support diff\" message", err)
	}
}

func TestDeleteRejectsKindWithoutDeleter(t *testing.T) {
	t.Run("by name", func(t *testing.T) {
		e := newEnv(t)
		err := e.runWith(t, readOnlyRegistry(), "delete", "node", "pve1")
		if err == nil || !strings.Contains(err.Error(), "resource type Node does not support delete") {
			t.Fatalf("delete error = %v, want a \"does not support delete\" message", err)
		}
	})

	t.Run("by manifest", func(t *testing.T) {
		e := newEnv(t)
		path := writeManifest(t, nodeDoc)
		err := e.runWith(t, readOnlyRegistry(), "delete", "-f", path)
		if err == nil || !strings.Contains(err.Error(), "resource type Node does not support delete") {
			t.Fatalf("delete error = %v, want a \"does not support delete\" message", err)
		}
	})
}

func TestStartRejectsKindWithoutStarter(t *testing.T) {
	e := newEnv(t)
	err := e.runWith(t, readOnlyRegistry(), "start", "node", "pve1")
	if err == nil || !strings.Contains(err.Error(), "resource type Node does not support start") {
		t.Fatalf("start error = %v, want a \"does not support start\" message", err)
	}
}

// The built-in Node kind (#73) is read-only: every writing verb says so
// in words a user can act on, not only that the verb is unsupported.
func TestBuiltinNodeIsReadOnly(t *testing.T) {
	const readOnly = "kind Node is read-only"

	t.Run("apply", func(t *testing.T) {
		e := newEnv(t)
		_ = e.run(t, "apply", "-f", writeManifest(t, nodeDoc))
		if !strings.Contains(e.stderr.String(), readOnly) {
			t.Errorf("stderr = %q, want %q", e.stderr.String(), readOnly)
		}
	})
	t.Run("diff", func(t *testing.T) {
		e := newEnv(t)
		err := e.run(t, "diff", "-f", writeManifest(t, nodeDoc))
		if err == nil || !strings.Contains(err.Error(), readOnly) {
			t.Errorf("diff error = %v, want %q", err, readOnly)
		}
	})
	t.Run("delete by name", func(t *testing.T) {
		e := newEnv(t)
		err := e.run(t, "delete", "node", "pve1")
		if err == nil || !strings.Contains(err.Error(), readOnly) {
			t.Errorf("delete error = %v, want %q", err, readOnly)
		}
	})
	t.Run("delete by manifest", func(t *testing.T) {
		e := newEnv(t)
		err := e.run(t, "delete", "-f", writeManifest(t, nodeDoc))
		if err == nil || !strings.Contains(err.Error(), readOnly) {
			t.Errorf("delete error = %v, want %q", err, readOnly)
		}
	})
}

func TestGetNodeBuiltin(t *testing.T) {
	e := newEnv(t)
	if err := e.run(t, "get", "no"); err != nil {
		t.Fatalf("get no: %v", err)
	}
	for _, want := range []string{"NAME", "pve1", "pve2"} {
		if !strings.Contains(e.stdout.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, e.stdout.String())
		}
	}
}

func TestBuiltinStorageIsReadOnly(t *testing.T) {
	e := newEnv(t)
	err := e.run(t, "delete", "storage", "local")
	if err == nil || !strings.Contains(err.Error(), "kind Storage is read-only") {
		t.Errorf("delete storage error = %v, want \"kind Storage is read-only\"", err)
	}
}
