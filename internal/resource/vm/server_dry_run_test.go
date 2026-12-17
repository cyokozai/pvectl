package vm

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
	"github.com/cyokozai/pvectl/internal/verbose"
)

const cloneCreateManifest = `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: cloned
spec:
  targetNode: pve1
  clone: db
`

var serverDryRun = resource.ApplyOptions{DryRun: resource.DryRunServer}

// TestServerDryRunCreateChecksTheCluster covers #69: a server-side
// dry-run of a create reads what the create depends on instead of
// reporting success unconditionally.
func TestServerDryRunCreateChecksTheCluster(t *testing.T) {
	t.Run("unknown targetNode errors", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(newVMManifest, "targetNode: pve1", "targetNode: pve9", 1)
		_, err := apply(t, f, doc, serverDryRun)
		if err == nil || !strings.Contains(err.Error(), `"pve9"`) || !strings.Contains(err.Error(), "pve1, pve2") {
			t.Fatalf("Apply() error = %v, want an unknown-node error that names pve9 and the known nodes", err)
		}
		if len(f.Creates) != 0 {
			t.Errorf("Creates = %+v", f.Creates)
		}
	})

	t.Run("unknown clone source errors", func(t *testing.T) {
		f := seededFake()
		doc := strings.Replace(cloneCreateManifest, "clone: db", "clone: no-such-template", 1)
		_, err := apply(t, f, doc, serverDryRun)
		if err == nil || !strings.Contains(err.Error(), `clone source "no-such-template"`) || !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("Apply() error = %v, want a clone source not-found error", err)
		}
		if len(f.Clones) != 0 {
			t.Errorf("Clones = %+v", f.Clones)
		}
	})

	t.Run("a container is not a clone source", func(t *testing.T) {
		doc := strings.Replace(cloneCreateManifest, "clone: db", "clone: ct-1", 1)
		if _, err := apply(t, seededFake(), doc, serverDryRun); err == nil || !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("Apply() error = %v, want not found", err)
		}
	})

	t.Run("existing node and clone source report created", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, cloneCreateManifest, serverDryRun)
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionCreated || len(res.Warnings) != 0 {
			t.Errorf("result = %+v, want created without warnings", res)
		}
		if len(f.Creates)+len(f.Clones)+len(f.Updates)+len(f.Raws) != 0 {
			t.Error("server dry-run must not write")
		}
	})

	t.Run("direct create on an existing node reports created", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, newVMManifest, serverDryRun)
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionCreated || len(res.Warnings) != 0 {
			t.Errorf("result = %+v, want created without warnings", res)
		}
	})

	t.Run("an offline node is a warning", func(t *testing.T) {
		f := seededFake()
		f.Nodes[0].Status = "offline"
		res, err := apply(t, f, newVMManifest, serverDryRun)
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionCreated || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "offline") {
			t.Errorf("result = %+v, want created with an offline warning", res)
		}
	})

	t.Run("an unreadable node list is a warning, not a pass", func(t *testing.T) {
		// The name lookup reads the node list first (#119); only the
		// node check's read fails here.
		c := &listNodesFailsAfter{Fake: seededFake(), ok: 1, err: errors.New("403 Forbidden")}
		res, err := NewHandler().Apply(context.Background(), c, manifest(t, newVMManifest), serverDryRun)
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "spec.targetNode") || !strings.Contains(res.Warnings[0], "403") {
			t.Errorf("Warnings = %q, want one saying the node was not checked and why", res.Warnings)
		}
	})

	t.Run("a node list the name lookup cannot read stops the create", func(t *testing.T) {
		// Not finding the name is not proof that the VM does not exist
		// while the per-node lists are unread (#119).
		f := seededFake()
		f.Err = map[string]error{"ListNodes": errors.New("403 Forbidden")}
		if _, err := apply(t, f, newVMManifest, serverDryRun); err == nil || !strings.Contains(err.Error(), "403") {
			t.Fatalf("Apply() error = %v, want the node list error", err)
		}
	})

	t.Run("a pinned vmid held by a container errors", func(t *testing.T) {
		doc := strings.Replace(newVMManifest, "targetNode: pve1", "targetNode: pve1\n  vmid: 200", 1)
		if _, err := apply(t, seededFake(), doc, serverDryRun); err == nil || !strings.Contains(err.Error(), "vmid 200") {
			t.Fatalf("Apply() error = %v, want the vmid to be reported as taken", err)
		}
	})

	t.Run("the checks are logged at -v", func(t *testing.T) {
		var buf bytes.Buffer
		ctx := verbose.NewContext(context.Background(), verbose.New(verbose.LevelPlan, &buf))
		doc := strings.Replace(cloneCreateManifest, "targetNode: pve1", "targetNode: pve1\n  vmid: 150", 1)
		if _, err := NewHandler().Apply(ctx, seededFake(), manifest(t, doc), serverDryRun); err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		for _, want := range []string{`node "pve1"`, `clone source "db"`, "vmid 150"} {
			if !strings.Contains(buf.String(), want) {
				t.Errorf("-v log missing %q:\n%s", want, buf.String())
			}
		}
	})
}

// listNodesFailsAfter lets the first ok ListNodes calls through and
// fails the rest with err.
type listNodesFailsAfter struct {
	*apitest.Fake
	ok  int
	err error
}

func (c *listNodesFailsAfter) ListNodes(ctx context.Context) ([]api.NodeSummary, error) {
	if c.ok > 0 {
		c.ok--
		return c.Fake.ListNodes(ctx)
	}
	return nil, c.err
}
