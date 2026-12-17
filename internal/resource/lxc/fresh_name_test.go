package lxc

import (
	"context"
	"errors"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
)

// freshDBFake is seededFake right after vmid 201 ("db", stopped) was
// created: pvestatd has not refreshed /cluster/resources yet, so the
// row has no name. Its config already carries hostname.
func freshDBFake(hostname string) *apitest.Fake {
	f := seededFake()
	f.GuestList[1].Name = ""
	f.Configs[201]["hostname"] = hostname
	return f
}

// A container created seconds ago is listed without a name. Looking it
// up by name falls back to the hostname in the config of the nameless
// rows (#116).
func TestFindByNameFreshContainer(t *testing.T) {
	ctx := context.Background()
	h := NewHandler()

	t.Run("hostname matches/get", func(t *testing.T) {
		obj, err := h.Get(ctx, freshDBFake("db"), "db", resource.ReadOptions{})
		if err != nil {
			t.Fatalf("Get() error = %v, want the fresh container found", err)
		}
		if got := obj.(*LinuxContainer).Spec.VMID; got == nil || *got != 201 {
			t.Errorf("vmid = %v, want 201", got)
		}
	})
	t.Run("hostname matches/delete", func(t *testing.T) {
		f := freshDBFake("db")
		if err := h.Delete(ctx, f, "db"); err != nil {
			t.Fatalf("Delete() error = %v, want the fresh container deleted", err)
		}
		if len(f.Deletes) != 1 || f.Deletes[0].VMID != 201 {
			t.Errorf("deletes = %+v, want vmid 201", f.Deletes)
		}
	})
	t.Run("hostname differs", func(t *testing.T) {
		f := freshDBFake("db-2")
		if err := h.Delete(ctx, f, "db"); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("Delete() error = %v, want ErrNotFound", err)
		}
		if len(f.Deletes) != 0 {
			t.Errorf("deletes = %+v, want none", f.Deletes)
		}
	})
	t.Run("a nameless VM is not a container", func(t *testing.T) {
		f := seededFake()
		f.GuestList[3].Name = "" // vmid 101, qemu
		f.Configs[101]["name"] = "web-02"
		f.Configs[101]["hostname"] = "web-02"
		reads := &configReads{Fake: f}
		if _, err := h.Get(ctx, reads, "web-02", resource.ReadOptions{}); !errors.Is(err, api.ErrNotFound) {
			t.Fatalf("Get() error = %v, want ErrNotFound", err)
		}
		if reads.lxc != 0 {
			t.Errorf("config reads = %d, want 0 for a VM row", reads.lxc)
		}
	})
	t.Run("container gone since the listing", func(t *testing.T) {
		f := freshDBFake("db")
		// vmid 202: a nameless row whose container was destroyed before
		// its config could be read. It is skipped, not reported.
		f.GuestList = append([]api.GuestSummary{{VMID: 202, Node: "pve1", Type: "lxc", Status: "stopped"}}, f.GuestList...)
		obj, err := h.Get(ctx, f, "db", resource.ReadOptions{})
		if err != nil {
			t.Fatalf("Get() error = %v, want the gone row skipped", err)
		}
		if got := obj.(*LinuxContainer).Spec.VMID; got == nil || *got != 201 {
			t.Errorf("vmid = %v, want 201", got)
		}
	})
	t.Run("config read fails", func(t *testing.T) {
		f := freshDBFake("db")
		boom := errors.New("boom")
		f.Err = map[string]error{"LxcConfig": boom}
		if err := h.Delete(ctx, f, "db"); !errors.Is(err, boom) {
			t.Fatalf("Delete() error = %v, want the config read error", err)
		}
	})
}

// Looking up by name reads configs only when no row carries the name.
func TestFindByNameReadsConfigOnlyOnMiss(t *testing.T) {
	ctx := context.Background()
	h := NewHandler()

	// Found by name: the nameless row (vmid 201) is not read.
	reads := &configReads{Fake: freshDBFake("db")}
	if _, err := h.findLxc(ctx, reads, "web-01"); err != nil {
		t.Fatal(err)
	}
	if reads.lxc != 0 {
		t.Errorf("config reads when found by name = %d, want 0", reads.lxc)
	}

	// Not found and no nameless row: nothing to read.
	reads = &configReads{Fake: seededFake()}
	if _, err := h.findLxc(ctx, reads, "nope"); !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("findLxc() error = %v, want ErrNotFound", err)
	}
	if reads.lxc != 0 {
		t.Errorf("config reads without nameless rows = %d, want 0", reads.lxc)
	}

	// Not found by name: only the nameless lxc row is read.
	reads = &configReads{Fake: freshDBFake("db")}
	if _, err := h.findLxc(ctx, reads, "db"); err != nil {
		t.Fatal(err)
	}
	if reads.lxc != 1 {
		t.Errorf("config reads on a miss = %d, want 1", reads.lxc)
	}
}
