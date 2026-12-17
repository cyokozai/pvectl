package vm

import (
	"context"
	"errors"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
)

// freshDBFake is seededFake right after vmid 101 ("db", stopped) was
// created: pvestatd has not refreshed /cluster/resources yet, so the
// row has no name. Its config already carries configName.
func freshDBFake(configName string) *apitest.Fake {
	f := seededFake()
	f.GuestList[1].Name = ""
	f.Configs[101]["name"] = configName
	return f
}

// A VM created seconds ago is listed without a name. Looking it up by
// name falls back to the config of the nameless rows (#116).
func TestFindByNameFreshGuest(t *testing.T) {
	ctx := context.Background()
	h := NewHandler()

	t.Run("config name matches/get", func(t *testing.T) {
		obj, err := h.Get(ctx, freshDBFake("db"), "db", resource.ReadOptions{})
		if err != nil {
			t.Fatalf("Get() error = %v, want the fresh VM found", err)
		}
		if got := obj.(*VM).Spec.VMID; got == nil || *got != 101 {
			t.Errorf("vmid = %v, want 101", got)
		}
	})
	t.Run("config name matches/delete", func(t *testing.T) {
		f := freshDBFake("db")
		if err := h.Delete(ctx, f, "db"); err != nil {
			t.Fatalf("Delete() error = %v, want the fresh VM deleted", err)
		}
		if len(f.Deletes) != 1 || f.Deletes[0].VMID != 101 {
			t.Errorf("deletes = %+v, want vmid 101", f.Deletes)
		}
	})
	t.Run("config name differs", func(t *testing.T) {
		f := freshDBFake("db-2")
		if err := h.Delete(ctx, f, "db"); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("Delete() error = %v, want ErrNotFound", err)
		}
		if len(f.Deletes) != 0 {
			t.Errorf("deletes = %+v, want none", f.Deletes)
		}
	})
	t.Run("a nameless container is not a VM", func(t *testing.T) {
		f := seededFake()
		f.GuestList[2].Name = "" // vmid 200, lxc
		f.Configs[200]["hostname"] = "ct-1"
		f.Configs[200]["name"] = "ct-1"
		reads := &configReads{Fake: f}
		if _, err := h.Get(ctx, reads, "ct-1", resource.ReadOptions{}); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("Get() error = %v, want ErrNotFound", err)
		}
		if reads.qemu != 0 {
			t.Errorf("config reads = %d, want 0 for a container row", reads.qemu)
		}
	})
	t.Run("guest gone since the listing", func(t *testing.T) {
		f := freshDBFake("db")
		// vmid 102: a nameless row whose guest was destroyed before its
		// config could be read. It is skipped, not reported.
		f.GuestList = append([]api.GuestSummary{{VMID: 102, Node: "pve1", Type: "qemu", Status: "stopped"}}, f.GuestList...)
		obj, err := h.Get(ctx, f, "db", resource.ReadOptions{})
		if err != nil {
			t.Fatalf("Get() error = %v, want the gone row skipped", err)
		}
		if got := obj.(*VM).Spec.VMID; got == nil || *got != 101 {
			t.Errorf("vmid = %v, want 101", got)
		}
	})
	t.Run("config read fails", func(t *testing.T) {
		f := freshDBFake("db")
		boom := errors.New("boom")
		f.Err = map[string]error{"QemuConfig": boom}
		if err := h.Delete(ctx, f, "db"); !errors.Is(err, boom) {
			t.Fatalf("Delete() error = %v, want the config read error", err)
		}
	})
}

// Looking up by name reads configs only when no row carries the name.
func TestFindByNameReadsConfigOnlyOnMiss(t *testing.T) {
	ctx := context.Background()
	h := NewHandler()

	// Found by name: the nameless row (vmid 101) is not read.
	f := freshDBFake("db")
	reads := &configReads{Fake: f}
	if _, err := h.findQemu(ctx, reads, "web-server"); err != nil {
		t.Fatal(err)
	}
	if reads.qemu != 0 {
		t.Errorf("config reads when found by name = %d, want 0", reads.qemu)
	}

	// Not found and no nameless row: nothing to read.
	reads = &configReads{Fake: seededFake()}
	if _, err := h.findQemu(ctx, reads, "nope"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("findQemu() error = %v, want ErrNotFound", err)
	}
	if reads.qemu != 0 {
		t.Errorf("config reads without nameless rows = %d, want 0", reads.qemu)
	}

	// Not found by name: only the nameless qemu row is read.
	reads = &configReads{Fake: freshDBFake("db")}
	if _, err := h.findQemu(ctx, reads, "db"); err != nil {
		t.Fatal(err)
	}
	if reads.qemu != 1 {
		t.Errorf("config reads on a miss = %d, want 1", reads.qemu)
	}
}
