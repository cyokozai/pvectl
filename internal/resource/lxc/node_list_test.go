package lxc

import (
	"context"
	"errors"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
)

// unlistedDBFake is seededFake within a second or two of vmid 201
// ("db" on pve2) being created: /cluster/resources has no row for it
// at all yet, while GET /nodes/pve2/lxc already lists it (#119).
func unlistedDBFake() *apitest.Fake {
	f := seededFake()
	f.Nodes = []api.NodeSummary{{Name: "pve1", Status: "online"}, {Name: "pve2", Status: "online"}}
	f.Unlist(201)
	return f
}

// A container created a moment ago is missing from /cluster/resources.
// Looking it up by name falls back to the per-node guest lists (#119).
func TestFindByNameUnlistedContainer(t *testing.T) {
	ctx := context.Background()
	h := NewHandler()

	t.Run("node list has it/get", func(t *testing.T) {
		obj, err := h.Get(ctx, unlistedDBFake(), "db", resource.ReadOptions{})
		if err != nil {
			t.Fatalf("Get() error = %v, want the unlisted container found", err)
		}
		ct := obj.(*LinuxContainer)
		if got := ct.Spec.VMID; got == nil || *got != 201 {
			t.Errorf("vmid = %v, want 201", got)
		}
		if ct.Status == nil || ct.Status.Node != "pve2" {
			t.Errorf("status = %+v, want node pve2", ct.Status)
		}
	})
	t.Run("node list has it/delete", func(t *testing.T) {
		f := unlistedDBFake()
		if err := h.Delete(ctx, f, "db"); err != nil {
			t.Fatalf("Delete() error = %v, want the unlisted container deleted", err)
		}
		if len(f.Deletes) != 1 || f.Deletes[0] != (api.GuestRef{VMID: 201, Node: "pve2", Type: "lxc"}) {
			t.Errorf("deletes = %+v, want vmid 201 on pve2", f.Deletes)
		}
	})
	t.Run("nowhere", func(t *testing.T) {
		if _, err := h.findLxc(ctx, unlistedDBFake(), "nope"); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("findLxc() error = %v, want ErrNotFound", err)
		}
	})
	t.Run("a VM in the node list is not a container", func(t *testing.T) {
		f := unlistedDBFake()
		f.Unlist(100) // qemu "vm-only"
		if _, err := h.findLxc(ctx, f, "vm-only"); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("findLxc() error = %v, want ErrNotFound", err)
		}
		for _, r := range f.NodeGuestReads {
			if r.Type != "lxc" {
				t.Errorf("node guest read %+v, want lxc lists only", r)
			}
		}
	})
	t.Run("node list read fails", func(t *testing.T) {
		f := unlistedDBFake()
		f.NodeGuestsErr = map[string]error{"pve2": api.ErrForbidden}
		if _, err := h.findLxc(ctx, f, "nope"); !errors.Is(err, api.ErrForbidden) {
			t.Fatalf("findLxc() error = %v, want ErrForbidden", err)
		}
	})
}

// The node lists are read only when /cluster/resources gave nothing,
// and only from online nodes.
func TestFindByNameReadsNodeListsOnlyOnMissLxc(t *testing.T) {
	ctx := context.Background()
	h := NewHandler()

	f := unlistedDBFake()
	if _, err := h.findLxc(ctx, f, "web-01"); err != nil {
		t.Fatal(err)
	}
	if len(f.NodeGuestReads) != 0 {
		t.Errorf("node list reads when found by name = %+v, want none", f.NodeGuestReads)
	}

	f = unlistedDBFake()
	f.Nodes[0].Status = "offline"
	if _, err := h.findLxc(ctx, f, "db"); err != nil {
		t.Fatal(err)
	}
	want := []apitest.NodeGuestRead{{Node: "pve2", Type: "lxc"}}
	if len(f.NodeGuestReads) != 1 || f.NodeGuestReads[0] != want[0] {
		t.Errorf("node list reads = %+v, want %+v", f.NodeGuestReads, want)
	}
}
