package vm

import (
	"context"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
)

// A running VM is not deleted: PVE would refuse with a bare 500, so
// Delete stops first with how to stop it (#112). The power state comes
// from status/current, not the cluster row (#109).
func TestDeleteRunningVM(t *testing.T) {
	f := seededFake() // vmid 101 "db" is stopped in the cluster row
	f.LiveStatus = map[int]string{101: "running"}
	err := NewHandler().deleteNamed(context.Background(), f, "db")
	if err == nil {
		t.Fatal("Delete() error = nil, want a running-guest error")
	}
	for _, w := range []string{`virtualmachine "db" is running`, "pvectl stop vm 101"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not mention %s", err, w)
		}
	}
	if len(f.Deletes) != 0 {
		t.Errorf("deletes = %+v, want none", f.Deletes)
	}
	if want := (api.GuestRef{VMID: 101, Node: "pve2", Type: "qemu"}); len(f.StatusReads) != 1 || f.StatusReads[0] != want {
		t.Errorf("status reads = %+v, want one of %+v", f.StatusReads, want)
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
