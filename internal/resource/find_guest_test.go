package resource

import (
	"context"
	"errors"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
)

// Only a vmid as Proxmox VE writes it is one. Other digits are kept apart
// from names, so that a command that acts on the guest can refuse them.
func TestParseGuestArg(t *testing.T) {
	for arg, want := range map[string]GuestArg{
		"120":                  {vmid: 120, digits: true},
		"0120":                 {digits: true},
		"0":                    {digits: true},
		"99999999999999999999": {digits: true},
		"web":                  {},
		"120a":                 {},
		"+120":                 {},
		"-120":                 {},
		"":                     {},
	} {
		want.name = arg
		if got := ParseGuestArg(arg, NumberOrName); got != want {
			t.Errorf("ParseGuestArg(%q) = %+v, want %+v", arg, got, want)
		}
	}
}

// While a node cannot be read, nobody knows whether a guest has the
// vmid, so the number must not fall through to a guest of that name.
func TestNumberIsNotANameWhileANodeIsUnread(t *testing.T) {
	f := &apitest.Fake{Nodes: []api.NodeSummary{{Name: "pve1", Status: "online"}}}
	f.AddGuest(api.GuestSummary{VMID: 150, Name: "140", Node: "pve1", Type: "qemu"}, nil)
	f.NodeGuestsErr = map[string]error{"pve1": api.ErrForbidden}
	ctx := context.Background()

	if g, err := FindGuest(ctx, f, VirtualMachine, ParseGuestArg("140", NumberOrName)); !errors.Is(err, api.ErrForbidden) {
		t.Errorf("FindGuest(argument 140) = %v, %v, want ErrForbidden", g, err)
	}
	if g, err := FindGuest(ctx, f, VirtualMachine, GuestNamed("140")); err != nil || g.VMID != 150 {
		t.Errorf("FindGuest(name 140) = %v, %v, want vmid 150", g, err)
	}
}
