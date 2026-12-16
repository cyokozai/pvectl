package api

import (
	"context"
	"errors"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// GuestStatus reads status/current, not /cluster/resources: right after
// a start or stop the cluster row still carries the old state, because
// pvestatd refreshes it only every few seconds (#109).
func TestGuestStatusReadsStatusCurrent(t *testing.T) {
	for _, typ := range []string{"qemu", "lxc"} {
		t.Run(typ, func(t *testing.T) {
			s := newTestServer(t)
			s.AddGuest(pvefake.Guest{VMID: 300, Name: "lagging", Node: "pve1", Type: typ, Status: "stopped", ClusterStatus: "running"})
			c := newTestClient(t, s)

			got, err := c.GuestStatus(context.Background(), &GuestRef{VMID: 300, Node: "pve1", Type: typ})
			if err != nil {
				t.Fatalf("GuestStatus() error = %v", err)
			}
			if got != "stopped" {
				t.Errorf("GuestStatus() = %q, want the live %q", got, "stopped")
			}
			path := "/api2/json/nodes/pve1/" + typ + "/300/status/current"
			if !s.SawRequest("GET", path) {
				t.Errorf("GuestStatus did not read %s: %v", path, s.Requests())
			}
		})
	}
}

func TestGuestStatusNotFound(t *testing.T) {
	s := newTestServer(t)
	c := newTestClient(t, s)

	_, err := c.GuestStatus(context.Background(), &GuestRef{VMID: 999, Node: "pve1", Type: "qemu"})
	if err == nil {
		t.Fatal("GuestStatus() error = nil, want an error for a missing guest")
	}
	if errors.Is(err, context.Canceled) {
		t.Errorf("GuestStatus() error = %v", err)
	}
}
