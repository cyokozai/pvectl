package api

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// GET /nodes/{node}/qemu and /lxc list the node's guests as the node
// sees them now, including one /cluster/resources does not have yet
// (#119).
func TestNodeGuests(t *testing.T) {
	s := newTestServer(t)
	s.AddNode("pve1", "online")
	s.AddGuest(pvefake.Guest{VMID: 100, Name: "web", Node: "pve1", Status: "running"})
	s.AddGuest(pvefake.Guest{VMID: 101, Name: "fresh", Node: "pve1", Unlisted: true})
	s.AddGuest(pvefake.Guest{VMID: 102, Name: "elsewhere", Node: "pve2"})
	s.AddGuest(pvefake.Guest{VMID: 200, Name: "ct", Node: "pve1", Type: "lxc", Status: "running"})
	c := newTestClient(t, s)
	ctx := context.Background()

	qemu, err := c.NodeGuests(ctx, "pve1", "qemu")
	if err != nil {
		t.Fatalf("NodeGuests(qemu) error = %v", err)
	}
	slices.SortFunc(qemu, func(a, b GuestSummary) int { return a.VMID - b.VMID })
	want := []GuestSummary{
		{VMID: 100, Name: "web", Node: "pve1", Type: "qemu", Status: "running"},
		{VMID: 101, Name: "fresh", Node: "pve1", Type: "qemu", Status: "stopped"},
	}
	if len(qemu) != len(want) {
		t.Fatalf("NodeGuests(qemu) = %+v, want %+v", qemu, want)
	}
	for i := range want {
		if qemu[i].VMID != want[i].VMID || qemu[i].Name != want[i].Name || qemu[i].Node != want[i].Node ||
			qemu[i].Type != want[i].Type || qemu[i].Status != want[i].Status {
			t.Errorf("NodeGuests(qemu)[%d] = %+v, want %+v", i, qemu[i], want[i])
		}
	}
	if !s.SawRequest("GET", "/api2/json/nodes/pve1/qemu") {
		t.Errorf("NodeGuests did not read /nodes/pve1/qemu: %v", s.Requests())
	}

	// The lxc list reports vmid as a string.
	lxc, err := c.NodeGuests(ctx, "pve1", "lxc")
	if err != nil {
		t.Fatalf("NodeGuests(lxc) error = %v", err)
	}
	if len(lxc) != 1 || lxc[0].VMID != 200 || lxc[0].Name != "ct" || lxc[0].Type != "lxc" || lxc[0].Node != "pve1" {
		t.Errorf("NodeGuests(lxc) = %+v, want vmid 200 ct", lxc)
	}
}

func TestNodeGuestsForbidden(t *testing.T) {
	s := newTestServer(t)
	s.PutNode(pvefake.Node{Name: "pve1", Status: "online", GuestsDenied: true})
	c := newTestClient(t, s)

	if _, err := c.NodeGuests(context.Background(), "pve1", "qemu"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("NodeGuests() error = %v, want ErrForbidden", err)
	}
}
