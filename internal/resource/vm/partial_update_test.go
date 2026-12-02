package vm

import (
	"context"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/resource"
)

// partialUpdateManifest declares only the node and a grown disk of the
// existing web-server. Sizing is not written, so it does not exist for
// this manifest (ADR-005) and must not be demanded (#71).
const partialUpdateManifest = `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: web-server
spec:
  targetNode: pve1
  disks:
    - name: scsi0
      size: 64G
      storage: local-lvm
`

// sizelessCreateManifest is a direct create with no sizing at all.
const sizelessCreateManifest = `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: new-vm
spec:
  targetNode: pve1
  disks:
    - name: scsi0
      size: 16G
      storage: local-lvm
`

func TestApplyPartialUpdateWithoutSizing(t *testing.T) {
	t.Run("apply updates an existing VM without cores and memory", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, partialUpdateManifest, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v, want the disk-only update to pass", err)
		}
		if res.Action != resource.ActionConfigured {
			t.Errorf("Action = %v, want configured", res.Action)
		}
		for _, u := range f.Updates {
			if _, ok := u.Params["cores"]; ok {
				t.Errorf("update sent cores although the manifest does not write it: %+v", u.Params)
			}
			if _, ok := u.Params["memory"]; ok {
				t.Errorf("update sent memory although the manifest does not write it: %+v", u.Params)
			}
		}
		if len(f.Raws) != 1 || !strings.HasSuffix(f.Raws[0].Path, "/resize") {
			t.Errorf("Raws = %+v, want one resize", f.Raws)
		}
	})

	t.Run("server dry-run of the update passes", func(t *testing.T) {
		f := seededFake()
		res, err := apply(t, f, partialUpdateManifest, resource.ApplyOptions{DryRun: resource.DryRunServer})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if res.Action != resource.ActionConfigured {
			t.Errorf("Action = %v, want configured", res.Action)
		}
	})

	t.Run("diff of the update passes and shows only the disk", func(t *testing.T) {
		res, err := NewHandler().Diff(context.Background(), seededFake(), manifest(t, partialUpdateManifest))
		if err != nil {
			t.Fatalf("Diff() error = %v, want the disk-only diff to pass", err)
		}
		for _, e := range res.Entries {
			if e.Key == "cores" || e.Key == "memory" {
				t.Errorf("diff shows %s although the manifest does not write it: %+v", e.Key, res.Entries)
			}
		}
	})
}

func TestApplyDirectCreateStillNeedsSizing(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts resource.ApplyOptions
	}{
		{"apply", resource.ApplyOptions{}},
		{"server dry-run", resource.ApplyOptions{DryRun: resource.DryRunServer}},
		// Without the server, create and update cannot be told apart;
		// the client dry-run keeps the earlier, stricter answer.
		{"client dry-run", resource.ApplyOptions{DryRun: resource.DryRunClient}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := seededFake()
			_, err := apply(t, f, sizelessCreateManifest, tc.opts)
			if err == nil {
				t.Fatal("Apply() error = nil, want the direct-create sizing error")
			}
			for _, want := range []string{"spec.resources.cpu.cores", "spec.resources.memory"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q missing %q", err.Error(), want)
				}
			}
			if len(f.Creates) != 0 {
				t.Errorf("Creates = %+v, want none", f.Creates)
			}
		})
	}

	t.Run("diff of a direct create without sizing errors", func(t *testing.T) {
		_, err := NewHandler().Diff(context.Background(), seededFake(), manifest(t, sizelessCreateManifest))
		if err == nil || !strings.Contains(err.Error(), "spec.resources.cpu.cores") {
			t.Fatalf("Diff() error = %v, want the direct-create sizing error", err)
		}
	})

	t.Run("a clone does not need sizing", func(t *testing.T) {
		doc := `
apiVersion: pve.io/v1alpha1
kind: VirtualMachine
metadata:
  name: cloned
spec:
  targetNode: pve2
  clone: db
`
		if _, err := apply(t, seededFake(), doc, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v, want a sizeless clone to pass", err)
		}
	})
}
