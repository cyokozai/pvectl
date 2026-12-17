package vm

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
)

// A manifest that pins a vmid owned by a guest with a different name
// must not be read as an update of that guest: the update sends name,
// so the other guest would be renamed (#82).
func TestApplyVMIDOwnedByOtherGuest(t *testing.T) {
	// seededFake: vmid 101 is the VM "db", vmid 200 is the container "ct-1".
	otherVM := strings.Replace(existingVMManifest, "vmid: 100", "vmid: 101", 1)
	otherVM = strings.Replace(otherVM, "targetNode: pve1", "targetNode: pve2", 1)
	container := strings.Replace(existingVMManifest, "vmid: 100", "vmid: 200", 1)

	cases := []struct {
		name string
		doc  string
		want []string
	}{
		{"another VM", otherVM, []string{"101", `"db"`, `"web-server"`}},
		{"a container", container, []string{"200", `"ct-1"`, `"web-server"`, "lxc"}},
	}
	modes := []struct {
		name string
		opts resource.ApplyOptions
	}{
		{"apply", resource.ApplyOptions{}},
		{"server dry-run", resource.ApplyOptions{DryRun: resource.DryRunServer}},
	}

	for _, tc := range cases {
		for _, m := range modes {
			t.Run(tc.name+"/"+m.name, func(t *testing.T) {
				f := seededFake()
				_, err := apply(t, f, tc.doc, m.opts)
				if err == nil {
					t.Fatal("Apply() error = nil, want an error naming the vmid's owner")
				}
				for _, w := range append(tc.want, "spec.vmid") {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q does not mention %s", err, w)
					}
				}
				if len(f.Updates)+len(f.Creates)+len(f.Raws)+len(f.Starts)+len(f.Stops) != 0 {
					t.Errorf("no writes expected: updates=%+v creates=%+v raws=%+v", f.Updates, f.Creates, f.Raws)
				}
			})
		}
		t.Run(tc.name+"/diff", func(t *testing.T) {
			_, err := NewHandler().Diff(context.Background(), seededFake(), manifest(t, tc.doc))
			if err == nil {
				t.Fatal("Diff() error = nil, want an error naming the vmid's owner")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %s", err, w)
				}
			}
		})
	}
}

// configReads counts QemuConfig calls, to show when resolving a pinned
// vmid reads the guest's config.
type configReads struct {
	*apitest.Fake
	qemu int
}

func (c *configReads) QemuConfig(ctx context.Context, ref *api.GuestRef) (map[string]any, error) {
	c.qemu++
	return c.Fake.QemuConfig(ctx, ref)
}

// freshFake is seededFake right after vmid 100 was created: pvestatd
// has not refreshed /cluster/resources yet, so the row has no name.
func freshFake(configName string) *apitest.Fake {
	f := seededFake()
	f.GuestList[0].Name = ""
	f.Configs[100]["name"] = configName
	return f
}

// A guest created seconds ago has an empty name in /cluster/resources.
// The owner check reads the name from the guest's config instead (#111).
func TestApplyVMIDOwnerFreshGuest(t *testing.T) {
	t.Run("config name matches/apply", func(t *testing.T) {
		f := freshFake("web-server")
		if _, err := apply(t, f, existingVMManifest, resource.ApplyOptions{}); err != nil {
			t.Fatalf("Apply() error = %v, want the fresh VM to be updated", err)
		}
		if len(f.Creates) != 0 {
			t.Errorf("creates = %+v, want none", f.Creates)
		}
	})
	t.Run("config name matches/diff", func(t *testing.T) {
		if _, err := NewHandler().Diff(context.Background(), freshFake("web-server"), manifest(t, existingVMManifest)); err != nil {
			t.Fatalf("Diff() error = %v", err)
		}
	})
	for _, other := range []string{"db-2", ""} {
		t.Run("config name "+strconv.Quote(other)+"/apply", func(t *testing.T) {
			f := freshFake(other)
			_, err := apply(t, f, existingVMManifest, resource.ApplyOptions{})
			if err == nil {
				t.Fatal("Apply() error = nil, want the vmid rejected as another guest's")
			}
			for _, w := range []string{"spec.vmid", "100", strconv.Quote(other)} {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %s", err, w)
				}
			}
			if len(f.Updates)+len(f.Creates)+len(f.Raws)+len(f.Starts)+len(f.Stops) != 0 {
				t.Errorf("no writes expected: updates=%+v raws=%+v", f.Updates, f.Raws)
			}
		})
	}
}

// Resolving a pinned vmid reads the config only when the cluster row
// has no name.
func TestResolveRefReadsConfigOnlyForNamelessRow(t *testing.T) {
	h := NewHandler()
	vmid := 100
	spec := &Spec{VMID: &vmid}

	named := &configReads{Fake: seededFake()}
	if _, err := h.resolveRef(context.Background(), named, "web-server", spec); err != nil {
		t.Fatal(err)
	}
	if named.qemu != 0 {
		t.Errorf("config reads for a named row = %d, want 0", named.qemu)
	}

	fresh := &configReads{Fake: freshFake("web-server")}
	if _, err := h.resolveRef(context.Background(), fresh, "web-server", spec); err != nil {
		t.Fatal(err)
	}
	if fresh.qemu != 1 {
		t.Errorf("config reads for a nameless row = %d, want 1", fresh.qemu)
	}
}
