package lxc

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
)

// A manifest that pins a vmid owned by a guest with a different name
// must not be read as an update of that guest: the update sends
// hostname, so the other container would be renamed (#82).
func TestApplyVMIDOwnedByOtherGuest(t *testing.T) {
	// seededFake: vmid 201 is the container "db", vmid 101 is the VM "web-01".
	otherCT := strings.Replace(existing(2, "8G"), "vmid: 200", "vmid: 201", 1)
	otherCT = strings.Replace(otherCT, "targetNode: pve1", "targetNode: pve2", 1)
	vm := strings.Replace(existing(2, "8G"), "vmid: 200", "vmid: 101", 1)

	cases := []struct {
		name string
		doc  string
		want []string
	}{
		{"another container", otherCT, []string{"201", `"db"`, `"web-01"`}},
		{"a VM", vm, []string{"101", `"web-01"`, "qemu", "not a LinuxContainer"}},
	}
	modes := []struct {
		name string
		mode resource.DryRunMode
	}{
		{"apply", resource.DryRunNone},
		{"server dry-run", resource.DryRunServer},
	}

	for _, tc := range cases {
		for _, m := range modes {
			t.Run(tc.name+"/"+m.name, func(t *testing.T) {
				f := templateFake()
				_, err := apply(t, f, tc.doc, m.mode)
				if err == nil {
					t.Fatal("Apply() error = nil, want an error naming the vmid's owner")
				}
				for _, w := range append(tc.want, "spec.vmid") {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q does not mention %s", err, w)
					}
				}
				writes := len(f.Updates) + len(f.Creates) + len(f.LxcUpdates) + len(f.LxcCreates) +
					len(f.Raws) + len(f.Starts) + len(f.Stops)
				if writes != 0 {
					t.Errorf("no writes expected: lxcUpdates=%+v raws=%+v", f.LxcUpdates, f.Raws)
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

// configReads counts LxcConfig calls, to show when resolving a pinned
// vmid reads the container's config.
type configReads struct {
	*apitest.Fake
	lxc int
}

func (c *configReads) LxcConfig(ctx context.Context, ref *api.GuestRef) (map[string]any, error) {
	c.lxc++
	return c.Fake.LxcConfig(ctx, ref)
}

// freshFake is templateFake right after vmid 200 was created: pvestatd
// has not refreshed /cluster/resources yet, so the row has no name.
func freshFake(hostname string) *apitest.Fake {
	f := templateFake()
	f.GuestList[0].Name = ""
	f.Configs[200]["hostname"] = hostname
	return f
}

// A container created seconds ago has an empty name in
// /cluster/resources. The owner check reads the hostname from the
// container's config instead (#111).
func TestApplyVMIDOwnerFreshContainer(t *testing.T) {
	doc := existing(2, "8G")
	t.Run("config hostname matches/apply", func(t *testing.T) {
		f := freshFake("web-01")
		if _, err := apply(t, f, doc, resource.DryRunNone); err != nil {
			t.Fatalf("Apply() error = %v, want the fresh container to be updated", err)
		}
		if len(f.LxcCreates) != 0 {
			t.Errorf("creates = %+v, want none", f.LxcCreates)
		}
	})
	t.Run("config hostname matches/diff", func(t *testing.T) {
		if _, err := NewHandler().Diff(context.Background(), freshFake("web-01"), manifest(t, doc)); err != nil {
			t.Fatalf("Diff() error = %v", err)
		}
	})
	for _, other := range []string{"db-2", ""} {
		t.Run("config hostname "+strconv.Quote(other)+"/apply", func(t *testing.T) {
			f := freshFake(other)
			_, err := apply(t, f, doc, resource.DryRunNone)
			if err == nil {
				t.Fatal("Apply() error = nil, want the vmid rejected as another container's")
			}
			for _, w := range []string{"spec.vmid", "200", strconv.Quote(other)} {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %s", err, w)
				}
			}
			writes := len(f.LxcUpdates) + len(f.LxcCreates) + len(f.Raws) + len(f.Starts) + len(f.Stops)
			if writes != 0 {
				t.Errorf("no writes expected: lxcUpdates=%+v raws=%+v", f.LxcUpdates, f.Raws)
			}
		})
	}
}

// Resolving a pinned vmid reads the config only when the cluster row's
// name is not the manifest's.
func TestResolveRefReadsConfigOnlyWhenNameDiffers(t *testing.T) {
	h := NewHandler()
	vmid := 200
	spec := &Spec{VMID: &vmid}

	named := &configReads{Fake: templateFake()}
	if _, err := h.resolveRef(context.Background(), named, "web-01", spec); err != nil {
		t.Fatal(err)
	}
	if named.lxc != 0 {
		t.Errorf("config reads for a named row = %d, want 0", named.lxc)
	}

	fresh := &configReads{Fake: freshFake("web-01")}
	if _, err := h.resolveRef(context.Background(), fresh, "web-01", spec); err != nil {
		t.Fatal(err)
	}
	if fresh.lxc != 1 {
		t.Errorf("config reads for a nameless row = %d, want 1", fresh.lxc)
	}
}

// placeholderFake is freshFake a little later: the cluster row carries
// Proxmox's placeholder name "CT<vmid>" instead of the hostname (#127).
func placeholderFake(hostname string) *apitest.Fake {
	f := freshFake(hostname)
	f.GuestList[0].Name = "CT200"
	return f
}

// The placeholder name is not the owner's name: the config's hostname
// decides whose vmid it is (#127).
func TestApplyVMIDOwnerPlaceholderName(t *testing.T) {
	doc := existing(2, "8G")
	t.Run("config hostname matches/apply", func(t *testing.T) {
		f := placeholderFake("web-01")
		res, err := apply(t, f, doc, resource.DryRunNone)
		if err != nil {
			t.Fatalf("Apply() error = %v, want the fresh container unchanged", err)
		}
		if res.Action != resource.ActionUnchanged {
			t.Errorf("action = %s, diff = %+v", res.Action, res.Diff)
		}
		if len(f.LxcUpdates)+len(f.LxcCreates)+len(f.Raws)+len(f.Starts)+len(f.Stops) != 0 {
			t.Errorf("no writes expected: lxcUpdates=%+v raws=%+v", f.LxcUpdates, f.Raws)
		}
	})
	t.Run("config hostname matches/diff", func(t *testing.T) {
		if _, err := NewHandler().Diff(context.Background(), placeholderFake("web-01"), manifest(t, doc)); err != nil {
			t.Fatalf("Diff() error = %v", err)
		}
	})
	t.Run("config hostname differs", func(t *testing.T) {
		f := placeholderFake("db-2")
		_, err := apply(t, f, doc, resource.DryRunNone)
		if err == nil {
			t.Fatal("Apply() error = nil, want the vmid rejected as another container's")
		}
		if !strings.Contains(err.Error(), `belongs to linuxcontainer "db-2"`) {
			t.Errorf("error %q does not name the owner by its hostname", err)
		}
		if len(f.LxcUpdates)+len(f.LxcCreates)+len(f.Raws)+len(f.Starts)+len(f.Stops) != 0 {
			t.Errorf("no writes expected: lxcUpdates=%+v raws=%+v", f.LxcUpdates, f.Raws)
		}
	})
	t.Run("config without hostname keeps the row name", func(t *testing.T) {
		f := placeholderFake("")
		delete(f.Configs[200], "hostname")
		_, err := apply(t, f, doc, resource.DryRunNone)
		if err == nil || !strings.Contains(err.Error(), `belongs to linuxcontainer "CT200"`) {
			t.Fatalf("Apply() error = %v, want the row's name", err)
		}
	})
	t.Run("config read fails", func(t *testing.T) {
		f := placeholderFake("web-01")
		f.Err = map[string]error{"LxcConfig": api.ErrNotFound}
		_, err := apply(t, f, doc, resource.DryRunNone)
		if !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("Apply() error = %v, want the config read error", err)
		}
		if len(f.LxcCreates) != 0 {
			t.Errorf("creates = %+v, want none", f.LxcCreates)
		}
	})
}

// A vmid owned by a guest of another kind is rejected from the row
// alone, even when the row's name differs.
func TestResolveRefDoesNotReadConfigOfOtherKind(t *testing.T) {
	vmid := 101 // the VM "web-01"
	reads := &configReads{Fake: seededFake()}
	if _, err := NewHandler().resolveRef(context.Background(), reads, "nope", &Spec{VMID: &vmid}); err == nil {
		t.Fatal("resolveRef() error = nil, want the vmid rejected")
	}
	if reads.lxc != 0 {
		t.Errorf("config reads = %d, want 0", reads.lxc)
	}
}
