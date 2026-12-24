package vm

import (
	"context"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
)

// unlistedPinnedFake is seededFake within a second or two of vmid 100
// ("web-server") being created: /cluster/resources has no row for it
// yet, while the node's VM list already has it (#119).
func unlistedPinnedFake() *apitest.Fake {
	f := seededFake()
	f.Unlist(100)
	return f
}

// The guest found by name is the one the manifest pins: that is an
// update of it, not a name taken by another VM (#129).
func TestApplyPinnedVMIDUnlistedGuest(t *testing.T) {
	changed := strings.Replace(existingVMManifest, "cores: 2", "cores: 4", 1)
	writes := func(f *apitest.Fake) int {
		return len(f.Updates) + len(f.Creates) + len(f.Raws) + len(f.Starts) + len(f.Stops)
	}
	modes := []struct {
		name string
		opts resource.ApplyOptions
	}{
		{"apply", resource.ApplyOptions{}},
		{"server dry-run", resource.ApplyOptions{DryRun: resource.DryRunServer}},
	}
	for _, m := range modes {
		t.Run("unchanged/"+m.name, func(t *testing.T) {
			f := unlistedPinnedFake()
			res, err := apply(t, f, existingVMManifest, m.opts)
			if err != nil {
				t.Fatalf("Apply() error = %v, want the unlisted VM unchanged", err)
			}
			if res.Action != resource.ActionUnchanged || writes(f) != 0 {
				t.Errorf("action = %s, diff = %+v, writes = %d", res.Action, res.Diff, writes(f))
			}
		})
	}
	t.Run("changed", func(t *testing.T) {
		f := unlistedPinnedFake()
		res, err := apply(t, f, changed, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v, want the unlisted VM updated", err)
		}
		if res.Action != resource.ActionConfigured || len(f.Updates) != 1 || len(f.Creates) != 0 {
			t.Errorf("action = %s, updates = %+v, creates = %+v", res.Action, f.Updates, f.Creates)
		}
	})
	t.Run("diff", func(t *testing.T) {
		d, err := NewHandler().Diff(context.Background(), unlistedPinnedFake(), manifest(t, changed))
		if err != nil {
			t.Fatalf("Diff() error = %v", err)
		}
		if len(d.Entries) != 1 || d.Entries[0].Key != "cores" {
			t.Errorf("Diff() = %+v, want cores only", d)
		}
	})
	t.Run("another vmid is still a taken name", func(t *testing.T) {
		f := unlistedPinnedFake()
		doc := strings.Replace(existingVMManifest, "vmid: 100", "vmid: 150", 1)
		_, err := apply(t, f, doc, resource.ApplyOptions{})
		if err == nil || !strings.Contains(err.Error(), "already exists as vmid 100") {
			t.Fatalf("Apply() error = %v, want the name reported as taken", err)
		}
		if writes(f) != 0 {
			t.Errorf("writes = %d, want none", writes(f))
		}
	})
	// The pool is only in the cluster row, so it cannot be checked yet.
	// The apply goes on and says so.
	t.Run("declared pool is reported as unchecked", func(t *testing.T) {
		f := unlistedPinnedFake()
		doc := strings.Replace(existingVMManifest, "spec:\n", "spec:\n  pool: web\n", 1)
		res, err := apply(t, f, doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if got := strings.Join(res.Warnings, "\n"); !strings.Contains(got, "spec.pool") || !strings.Contains(got, "not checked") {
			t.Errorf("warnings = %q, want spec.pool reported as not checked", got)
		}
	})
	t.Run("declared pool without spec.vmid", func(t *testing.T) {
		doc := strings.Replace(existingVMManifest, "  vmid: 100\n", "  pool: web\n", 1)
		res, err := apply(t, unlistedPinnedFake(), doc, resource.ApplyOptions{})
		if err != nil {
			t.Fatalf("Apply() error = %v", err)
		}
		if got := strings.Join(res.Warnings, "\n"); res.Action != resource.ActionUnchanged || !strings.Contains(got, "spec.pool") {
			t.Errorf("action = %s, warnings = %q", res.Action, got)
		}
	})
}
