package api

import (
	"context"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// countRequests counts how often the fake saw "METHOD path".
func countRequests(s *pvefake.Server, request string) int {
	n := 0
	for _, r := range s.Requests() {
		if r == request {
			n++
		}
	}
	return n
}

const listRequest = "GET /api2/json/cluster/resources"

// One client lives for one command, and the cluster list is read once
// for it: name resolution and the list itself share the answer (#95).
func TestListGuestsIsReadOncePerClient(t *testing.T) {
	s := newTestServer(t)
	c := newTestClient(t, s)
	ctx := context.Background()

	if _, err := c.ListGuests(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FindGuest(ctx, "web-server"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GuestByID(ctx, 101); err != nil {
		t.Fatal(err)
	}
	if got := countRequests(s, listRequest); got != 1 {
		t.Fatalf("cluster list read %d times, want 1", got)
	}
}

// A write makes the cached list stale: the next read goes back to the
// server and sees what the write did.
func TestListGuestsIsReadAgainAfterWrites(t *testing.T) {
	writes := map[string]func(ctx context.Context, c Client) error{
		"start": func(ctx context.Context, c Client) error {
			return c.StartGuest(ctx, &GuestRef{VMID: 101, Node: "pve2", Type: "qemu"})
		},
		"stop": func(ctx context.Context, c Client) error {
			return c.StopGuest(ctx, &GuestRef{VMID: 100, Node: "pve1", Type: "qemu"})
		},
		"create": func(ctx context.Context, c Client) error {
			return c.CreateQemu(ctx, "pve1", 300, map[string]any{"name": "fresh"})
		},
		"clone": func(ctx context.Context, c Client) error {
			return c.CloneQemu(ctx, &GuestRef{VMID: 100, Node: "pve1", Type: "qemu"}, map[string]any{"newid": 301})
		},
		"delete": func(ctx context.Context, c Client) error {
			return c.DeleteGuest(ctx, &GuestRef{VMID: 101, Node: "pve2", Type: "qemu"})
		},
		"update": func(ctx context.Context, c Client) error {
			return c.UpdateQemuConfig(ctx, &GuestRef{VMID: 100, Node: "pve1", Type: "qemu"}, map[string]any{"name": "renamed"})
		},
		"migrate": func(ctx context.Context, c Client) error {
			return c.MigrateGuest(ctx, &GuestRef{VMID: 101, Node: "pve2", Type: "qemu"}, "pve1", false)
		},
		"create lxc": func(ctx context.Context, c Client) error {
			return c.CreateLxc(ctx, "pve1", 302, map[string]any{"hostname": "ct"})
		},
		"raw put": func(ctx context.Context, c Client) error {
			return c.Raw().PutTask(ctx, "/nodes/pve1/qemu/100/config", map[string]any{"name": "renamed"})
		},
	}
	for name, write := range writes {
		t.Run(name, func(t *testing.T) {
			s := newTestServer(t)
			c := newTestClient(t, s)
			ctx := context.Background()

			if _, err := c.ListGuests(ctx); err != nil {
				t.Fatal(err)
			}
			if err := write(ctx, c); err != nil {
				t.Fatalf("write: %v", err)
			}
			if _, err := c.ListGuests(ctx); err != nil {
				t.Fatal(err)
			}
			if got := countRequests(s, listRequest); got != 2 {
				t.Fatalf("cluster list read %d times, want 2 (once before and once after the write)", got)
			}
		})
	}
}

// The cached answer is the caller's to keep: changing it must not leak
// into the next read.
func TestListGuestsReturnsACopy(t *testing.T) {
	s := newTestServer(t)
	c := newTestClient(t, s)
	ctx := context.Background()

	first, err := c.ListGuests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first[0].Name = "scribbled"
	second, err := c.ListGuests(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range second {
		if g.Name == "scribbled" {
			t.Fatalf("second read saw the first caller's change: %+v", second)
		}
	}
}
