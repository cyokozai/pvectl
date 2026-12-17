package vm

import (
	"context"
	"errors"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
)

// unlistedDBFake is seededFake within a second or two of vmid 101
// ("db" on pve2) being created: /cluster/resources has no row for it
// at all yet, while GET /nodes/pve2/qemu already lists it (#119).
func unlistedDBFake() *apitest.Fake {
	f := seededFake()
	f.Unlist(101)
	return f
}

// A VM created a moment ago is missing from /cluster/resources. Looking
// it up by name falls back to the per-node guest lists (#119).
func TestFindByNameUnlistedGuest(t *testing.T) {
	ctx := context.Background()
	h := NewHandler()

	t.Run("node list has it/get", func(t *testing.T) {
		obj, err := h.Get(ctx, unlistedDBFake(), "db", resource.ReadOptions{})
		if err != nil {
			t.Fatalf("Get() error = %v, want the unlisted VM found", err)
		}
		vm := obj.(*VM)
		if got := vm.Spec.VMID; got == nil || *got != 101 {
			t.Errorf("vmid = %v, want 101", got)
		}
		if vm.Status == nil || vm.Status.Node != "pve2" {
			t.Errorf("status = %+v, want node pve2", vm.Status)
		}
	})
	t.Run("node list has it/start", func(t *testing.T) {
		f := unlistedDBFake()
		if err := h.Start(ctx, f, "db"); err != nil {
			t.Fatalf("Start() error = %v, want the unlisted VM started", err)
		}
		if len(f.Starts) != 1 || f.Starts[0] != (api.GuestRef{VMID: 101, Node: "pve2", Type: "qemu"}) {
			t.Errorf("starts = %+v, want vmid 101 on pve2", f.Starts)
		}
	})
	t.Run("nowhere", func(t *testing.T) {
		if _, err := h.findQemu(ctx, unlistedDBFake(), "nope"); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("findQemu() error = %v, want ErrNotFound", err)
		}
	})
	t.Run("a container in the node list is not a VM", func(t *testing.T) {
		f := seededFake()
		f.Unlist(200) // lxc "ct-1"
		if _, err := h.findQemu(ctx, f, "ct-1"); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("findQemu() error = %v, want ErrNotFound", err)
		}
		for _, r := range f.NodeGuestReads {
			if r.Type != "qemu" {
				t.Errorf("node guest read %+v, want qemu lists only", r)
			}
		}
	})
	t.Run("same name on two nodes", func(t *testing.T) {
		f := unlistedDBFake()
		f.AddGuest(api.GuestSummary{VMID: 102, Name: "db", Node: "pve1"}, map[string]any{"name": "db"})
		f.Unlist(102)
		if _, err := h.findQemu(ctx, f, "db"); !errors.Is(err, api.ErrAmbiguousName) {
			t.Fatalf("findQemu() error = %v, want ErrAmbiguousName", err)
		}
	})
	t.Run("node list read fails", func(t *testing.T) {
		// A refused read is returned, not taken for "no such VM": apply
		// would otherwise go on to create a duplicate.
		f := unlistedDBFake()
		f.NodeGuestsErr = map[string]error{"pve1": api.ErrForbidden}
		if _, err := h.findQemu(ctx, f, "nope"); !errors.Is(err, api.ErrForbidden) {
			t.Fatalf("findQemu() error = %v, want ErrForbidden", err)
		}
	})
	t.Run("node listing fails", func(t *testing.T) {
		f := unlistedDBFake()
		boom := errors.New("boom")
		f.Err = map[string]error{"ListNodes": boom}
		if _, err := h.findQemu(ctx, f, "nope"); !errors.Is(err, boom) {
			t.Fatalf("findQemu() error = %v, want the ListNodes error", err)
		}
	})
	t.Run("apply with a pinned vmid does not duplicate the name", func(t *testing.T) {
		f := unlistedDBFake()
		vmid := 150
		_, err := h.resolveRef(ctx, f, "db", &Spec{VMID: &vmid})
		if err == nil {
			t.Fatal("resolveRef() error = nil, want the existing db reported")
		}
	})
}

// The node lists are read only when /cluster/resources gave nothing,
// and only from online nodes.
func TestFindByNameReadsNodeListsOnlyOnMiss(t *testing.T) {
	ctx := context.Background()
	h := NewHandler()

	// Found by name: no node list is read.
	f := unlistedDBFake()
	if _, err := h.findQemu(ctx, f, "web-server"); err != nil {
		t.Fatal(err)
	}
	if len(f.NodeGuestReads) != 0 {
		t.Errorf("node list reads when found by name = %+v, want none", f.NodeGuestReads)
	}

	// Found through the #116 config fallback: no node list is read.
	f = freshDBFake("db")
	if _, err := h.findQemu(ctx, f, "db"); err != nil {
		t.Fatal(err)
	}
	if len(f.NodeGuestReads) != 0 {
		t.Errorf("node list reads when found by config = %+v, want none", f.NodeGuestReads)
	}

	// Missing: every online node is read once, offline ones are skipped.
	f = unlistedDBFake()
	f.Nodes = append(f.Nodes, api.NodeSummary{Name: "pve3", Status: "offline"})
	if _, err := h.findQemu(ctx, f, "db"); err != nil {
		t.Fatal(err)
	}
	want := []apitest.NodeGuestRead{{Node: "pve1", Type: "qemu"}, {Node: "pve2", Type: "qemu"}}
	if len(f.NodeGuestReads) != len(want) {
		t.Fatalf("node list reads = %+v, want %+v", f.NodeGuestReads, want)
	}
	for i := range want {
		if f.NodeGuestReads[i] != want[i] {
			t.Errorf("node list read %d = %+v, want %+v", i, f.NodeGuestReads[i], want[i])
		}
	}
}
