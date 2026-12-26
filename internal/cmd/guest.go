package cmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/resource"
)

// vmidHelp is the part of a command's help on naming a guest by vmid.
const vmidHelp = `A VM or an LXC container is given by its name or its vmid. A number is
taken as a vmid first, and as a name only when no guest of that TYPE has
the vmid. Use the vmid when several guests share a name.`

// vmidOnlyHelp is vmidHelp for the commands that act on a guest.
const vmidOnlyHelp = `A VM or an LXC container is given by its name or its vmid. A number is
always a vmid here, never a name. Use the vmid when several guests share
a name.`

// guestCommand is the command line being run, less TYPE and NAME, for
// the errors that suggest the same command with another guest.
type guestCommand struct {
	verb   string
	tail   string // what follows NAME, with its leading space
	vmOnly bool   // containers cannot do it
	vmTail string // follows tail for a VM: what containers cannot do
}

// with returns the command for the guest of kind with that vmid, or ""
// if it could only fail. It never takes a name: a name that is a number
// would reach the guest with that vmid instead.
func (g guestCommand) with(kind resource.GuestKind, vmid int) string {
	tail := g.tail
	if kind == resource.VirtualMachine {
		tail += g.vmTail
	} else if g.vmOnly {
		return ""
	}
	return fmt.Sprintf("pvectl %s %s %d%s", g.verb, kind.Arg, vmid, tail)
}

// findGuest is resource.FindGuest with an error that ends in a command
// the user can run, if there is one.
func findGuest(ctx context.Context, c api.Client, reg *resource.Registry, kind resource.GuestKind, arg resource.GuestArg, run guestCommand) (*resource.Guest, error) {
	g, err := resource.FindGuest(ctx, c, kind, arg)
	if ambiguous, ok := errors.AsType[*resource.AmbiguousGuestError](err); ok {
		if hint := run.with(kind, ambiguous.Guests[0].VMID); hint != "" {
			return nil, fmt.Errorf("%w; name one by its vmid, for example: %s", err, hint)
		}
	}
	if missing, ok := errors.AsType[*resource.GuestNotFoundError](err); ok {
		var hints []string
		if missing.Other != nil {
			// Suggest only a TYPE this registry has.
			if other, ok := resource.GuestKindOf(missing.Other.Type); ok {
				hint := run.with(other, missing.Other.VMID)
				if _, lookupErr := reg.Lookup(other.Arg); lookupErr == nil && hint != "" {
					hints = append(hints, hint)
				}
			}
		}
		intro := "use"
		if len(missing.Named) > 0 {
			if hint := run.with(kind, missing.Named[0].VMID); hint != "" {
				hints = append(hints, hint)
			}
			if len(missing.Named) > 1 {
				intro = "name one by its vmid, for example"
			}
		}
		if len(hints) > 0 {
			return nil, fmt.Errorf("%w; %s: %s", err, intro, strings.Join(hints, "; or: "))
		}
	}
	return g, err
}

// foundGuest is what one or more arguments resolved to.
type foundGuest struct {
	*resource.Guest
	err error
}

// findGuests resolves the arguments of a command, in order, with a guest
// given twice kept once.
//
// All of them are resolved before the command acts on any: after
// "delete vm web" has removed vmid 120, a later 120 would no longer be
// found, though it means the same guest.
func findGuests(ctx context.Context, c api.Client, reg *resource.Registry, kind resource.GuestKind, args []string, rule resource.NumberRule, run guestCommand) []foundGuest {
	all := make([]foundGuest, len(args))
	resource.ForEach(ctx, len(args), 0, func(ctx context.Context, i int) {
		all[i].Guest, all[i].err = findGuest(ctx, c, reg, kind, resource.ParseGuestArg(args[i], rule), run)
	})
	seen := map[int]bool{}
	var found []foundGuest
	for _, f := range all {
		if f.err == nil {
			if seen[f.VMID] {
				continue
			}
			seen[f.VMID] = true
		}
		found = append(found, f)
	}
	return found
}

// forEachGuest runs act on every guest args name and prints one result
// line each. It stops at the first failure, so the arguments before one
// that does not resolve are still acted on. Acting on one guest can take
// minutes, so each later guest is looked up again before its turn.
func forEachGuest(cmd *cobra.Command, c api.Client, reg *resource.Registry, h resource.GuestHandler, args []string, verb, done string,
	act func(context.Context, api.Client, *resource.Guest) error) error {
	for i, f := range findGuests(cmd.Context(), c, reg, h.GuestKind(), args, resource.NumberOnly, guestCommand{verb: verb}) {
		guest, err := f.Guest, f.err
		if err == nil && i > 0 {
			guest, err = resource.RefreshGuest(cmd.Context(), c, h.GuestKind(), guest)
		}
		if err != nil {
			return err
		}
		if err := act(cmd.Context(), c, guest); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", resourceID(h, guest.Label()), done)
	}
	return nil
}

// asGuestHandler narrows the handler of a command that takes guests only.
func asGuestHandler(h resource.Handler) (resource.GuestHandler, error) {
	gh, ok := h.(resource.GuestHandler)
	if !ok {
		return nil, fmt.Errorf("resource type %s is not a guest kind; this command takes a guest TYPE such as %q",
			h.GVK().Kind, resource.VirtualMachine.Arg)
	}
	return gh, nil
}
