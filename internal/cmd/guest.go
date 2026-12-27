package cmd

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/resource"
)

// vmidHelp is the part of a command's help on naming a guest by vmid.
const vmidHelp = `A VM or an LXC container is given by its name or its vmid. A number is
taken as a vmid first, and as a name only when no guest of that TYPE has
the vmid. Use the vmid when several guests share a name.`

// vmidOnlyHelp is vmidHelp for the commands that act on a guest.
const vmidOnlyHelp = `A VM or an LXC container is given by its name or its vmid. An argument of
digits only is always a vmid here, never a name. Use the vmid when several
guests share a name.`

// guestCommand is the command line being run, less TYPE and NAME, for
// the errors that suggest the same command with another guest.
type guestCommand struct {
	f      *cliopt.Factory // for the global flags
	verb   string
	tail   []string // what follows NAME
	vmOnly bool     // containers cannot do it
	vmTail []string // follows tail for a VM: what containers cannot do
}

// with returns the command for the guest of kind with that vmid, or ""
// if it could only fail. It never takes a name: a name that is a number
// would reach the guest with that vmid instead.
func (g guestCommand) with(kind resource.GuestKind, vmid int) string {
	var vmTail []string
	if kind == resource.VirtualMachine {
		vmTail = g.vmTail
	} else if g.vmOnly {
		return ""
	}
	return resource.CommandLine(globalArgs(g.f), []string{g.verb, kind.Arg, strconv.Itoa(vmid)}, g.tail, vmTail)
}

// globalArgs are the flags the user gave that choose the cluster. Every
// command that pvectl suggests repeats them. PVECTL_* variables need no
// mention: they still hold in the shell the command is pasted into.
func globalArgs(f *cliopt.Factory) []string {
	var args []string
	if f.ConfigPath != "" {
		args = append(args, "--config", f.ConfigPath)
	}
	if f.ContextName != "" {
		args = append(args, "--context", f.ContextName)
	}
	return args
}

// withGlobalArgs completes the command that a handler's error suggests.
func withGlobalArgs(f *cliopt.Factory, err error) error {
	if s, ok := errors.AsType[*resource.SuggestionError](err); ok {
		s.Global = globalArgs(f)
	}
	return err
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

// guestAction is what a command does to a guest.
type guestAction func(context.Context, api.Client, *resource.Guest) error

// guestTarget is a guest that an argument or a manifest names.
type guestTarget struct {
	h   resource.GuestHandler
	arg resource.GuestArg
	act guestAction // nil for the commands that only read
}

// targetsOf are the guests that the arguments after TYPE name.
func targetsOf(h resource.GuestHandler, args []string, rule resource.NumberRule, act guestAction) []guestTarget {
	targets := make([]guestTarget, len(args))
	for i, arg := range args {
		targets[i] = guestTarget{h: h, arg: resource.ParseGuestArg(arg, rule), act: act}
	}
	return targets
}

// foundGuest is what one or more targets resolved to.
type foundGuest struct {
	guestTarget
	*resource.Guest
	err    error
	waited bool // for the lookup of another target
}

// current is the guest to act on or to show now, which is t.Guest looked
// up again if there was time for its vmid to change hands.
func (t foundGuest) current(ctx context.Context, c api.Client) (*resource.Guest, error) {
	if t.err != nil || !t.waited {
		return t.Guest, t.err
	}
	return resource.RefreshGuest(ctx, c, t.h.GuestKind(), t.Guest)
}

// findGuests resolves the targets of a command, in order, with a guest
// given twice kept once.
//
// All of them are resolved before the command acts on any: once "delete
// vm web 120" has removed web (vmid 120), 120 would no longer be found,
// and of two guests named web the one left would look like the only one.
func findGuests(ctx context.Context, c api.Client, reg *resource.Registry, targets []guestTarget, run guestCommand) []foundGuest {
	all := make([]foundGuest, len(targets))
	resource.ForEach(ctx, len(targets), 0, func(ctx context.Context, i int) {
		all[i].guestTarget = targets[i]
		all[i].waited = len(targets) > 1
		all[i].Guest, all[i].err = findGuest(ctx, c, reg, targets[i].h.GuestKind(), targets[i].arg, run)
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

// forEachGuest acts on every target and prints one result line each. It
// does nothing if any target does not resolve, and stops at the first
// action that fails. Looking up the others and acting on them can take
// minutes, so with several targets each guest is looked up again before
// its turn.
func forEachGuest(cmd *cobra.Command, f *cliopt.Factory, c api.Client, reg *resource.Registry, targets []guestTarget, verb, done string) error {
	found := findGuests(cmd.Context(), c, reg, targets, guestCommand{f: f, verb: verb})
	for _, t := range found {
		if t.err != nil {
			return t.err
		}
	}
	for _, t := range found {
		guest, err := t.current(cmd.Context(), c)
		if err != nil {
			return err
		}
		if err := t.act(cmd.Context(), c, guest); err != nil {
			return withGlobalArgs(f, err)
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s %s\n", resourceID(t.h, guest.Label()), done)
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
