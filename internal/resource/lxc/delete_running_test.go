package lxc

import (
	"context"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
)

// A running container is not deleted: PVE would refuse with a bare 500
// ("container is running"), so Delete stops first with how to stop it
// (#112). The power state comes from status/current, not the cluster
// row (#109).
func TestDeleteRunningContainer(t *testing.T) {
	f := seededFake() // vmid 201 "db" is stopped in the cluster row
	f.LiveStatus = map[int]string{201: "running"}
	err := NewHandler().deleteNamed(context.Background(), f, "db")
	if err == nil {
		t.Fatal("Delete() error = nil, want a running-guest error")
	}
	for _, w := range []string{`linuxcontainer "db" is running`, "pvectl stop lxc 201"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not mention %s", err, w)
		}
	}
	if len(f.Deletes) != 0 {
		t.Errorf("deletes = %+v, want none", f.Deletes)
	}
	if want := (api.GuestRef{VMID: 201, Node: "pve2", Type: "lxc"}); len(f.StatusReads) != 1 || f.StatusReads[0] != want {
		t.Errorf("status reads = %+v, want one of %+v", f.StatusReads, want)
	}
}

func TestDeleteStoppedContainer(t *testing.T) {
	f := seededFake()
	if err := NewHandler().deleteNamed(context.Background(), f, "db"); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if len(f.Deletes) != 1 || f.Deletes[0].VMID != 201 {
		t.Errorf("deletes = %+v", f.Deletes)
	}
}

func TestDeleteStatusReadFails(t *testing.T) {
	f := seededFake()
	f.Err = map[string]error{"GuestStatus": api.ErrNotFound}
	if err := NewHandler().deleteNamed(context.Background(), f, "db"); err == nil {
		t.Fatal("Delete() error = nil, want the status read error")
	}
	if len(f.Deletes) != 0 {
		t.Errorf("deletes = %+v, want none", f.Deletes)
	}
}
