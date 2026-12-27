package resource

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/verbose"
)

// GuestKind ties a resource kind to the Proxmox VE guest type behind it.
type GuestKind struct {
	Kind string // as Handler.GVK().Kind reports it
	Type string // "qemu" | "lxc", as the guest lists report it
	Arg  string // the TYPE that pvectl's hints suggest

	nameKey     string // the config key that holds the guest's name
	placeholder string // the name listed until the config is read (#127)
}

// The guest kinds.
var (
	VirtualMachine = GuestKind{Kind: "VirtualMachine", Type: "qemu", Arg: "vm", nameKey: "name", placeholder: "VM %d"}
	LinuxContainer = GuestKind{Kind: "LinuxContainer", Type: "lxc", Arg: "lxc", nameKey: "hostname", placeholder: "CT%d"}
)

// GuestKindOf returns the kind of a guest type.
func GuestKindOf(guestType string) (GuestKind, bool) {
	for _, k := range []GuestKind{VirtualMachine, LinuxContainer} {
		if k.Type == guestType {
			return k, true
		}
	}
	return GuestKind{}, false
}

func (k GuestKind) id() string { return strings.ToLower(k.Kind) }

// unnamed reports a row that does not carry the guest's own name.
func (k GuestKind) unnamed(g *api.GuestSummary) bool {
	return g.Name == "" || g.Name == fmt.Sprintf(k.placeholder, g.VMID)
}

// GuestArg says which guest is meant. Build one with GuestNamed,
// GuestDeclared or ParseGuestArg: only what a user types can be a vmid.
type GuestArg struct {
	name     string
	vmid     int  // 0: a name only
	digits   bool // typed as digits only, a vmid or not
	rule     NumberRule
	declared *int // the vmid that the guest of that name must have
}

// NumberRule says what a number means when no guest has it as its vmid.
type NumberRule int

const (
	// NumberOrName takes it for a name. It is for commands that only read.
	NumberOrName NumberRule = iota
	// NumberOnly refuses it, and with it any other argument of digits
	// only ("0120") and an empty one. It is for commands that act on the
	// guest: the guest with that name is seldom the one that was meant.
	NumberOnly
)

// GuestNamed is a guest a manifest names. "120" is a name here too.
func GuestNamed(name string) GuestArg { return GuestArg{name: name} }

// GuestDeclared is GuestNamed with the manifest's spec.vmid, nil if it
// has none. A guest of that name with another vmid is an error (#162).
func GuestDeclared(name string, vmid *int) GuestArg { return GuestArg{name: name, declared: vmid} }

// ParseGuestArg reads a command line argument. A decimal number is the
// vmid of a guest; rule says what it is if no guest has that vmid (#158).
func ParseGuestArg(arg string, rule NumberRule) GuestArg {
	a := GuestArg{name: arg, rule: rule, digits: arg != "" && strings.Trim(arg, "0123456789") == ""}
	if n, err := strconv.Atoi(arg); err == nil && n > 0 && strconv.Itoa(n) == arg {
		a.vmid = n
	}
	return a
}

// Guest is a guest that FindGuest resolved.
type Guest struct {
	api.GuestSummary
	// ByNumber: the user gave a number, which was the vmid or else the
	// name. Messages then carry the vmid, to say which guest it reached.
	ByNumber bool
}

// Label names the guest in results: web, or web (vmid 140).
func (g *Guest) Label() string { return g.label(g.displayName()) }

// String names the guest in messages: "web", or "web" (vmid 140).
func (g *Guest) String() string { return g.label(strconv.Quote(g.displayName())) }

func (g *Guest) label(name string) string {
	if g.ByNumber {
		return fmt.Sprintf("%s (vmid %d)", name, g.VMID)
	}
	return name
}

func (g *Guest) displayName() string { return cmp.Or(g.Name, strconv.Itoa(g.VMID)) }

// AmbiguousGuestError reports a name that several guests of a kind
// share. It matches api.ErrAmbiguousName.
type AmbiguousGuestError struct {
	Kind   GuestKind
	Name   string
	Guests []api.GuestSummary
}

func (e *AmbiguousGuestError) Error() string {
	return fmt.Sprintf("%s %q matches %s", e.Kind.id(), e.Name, vmidsAndNodes(e.Guests))
}

func vmidsAndNodes(guests []api.GuestSummary) string {
	return vmids(guests, func(g api.GuestSummary) string { return fmt.Sprintf("%d (node %s)", g.VMID, g.Node) })
}

func vmids(guests []api.GuestSummary, format func(api.GuestSummary) string) string {
	ids := make([]string, len(guests))
	for i, g := range guests {
		ids[i] = format(g)
	}
	if len(ids) == 1 {
		return "vmid " + ids[0]
	}
	return "vmids " + strings.Join(ids, ", ")
}

func (e *AmbiguousGuestError) Unwrap() error { return api.ErrAmbiguousName }

// GuestNotFoundError reports an argument that no guest of a kind
// matches. It matches api.ErrNotFound.
type GuestNotFoundError struct {
	Kind GuestKind
	// Arg is the argument as it was given.
	Arg string
	// Other is a guest of another kind that Arg does match, if any.
	Other *api.GuestSummary
	// Named are the guests of Kind that have the digits Arg as their
	// name, by vmid, where NumberOnly kept it from meaning them.
	Named []api.GuestSummary

	arg GuestArg
}

func (e *GuestNotFoundError) Error() string {
	msg := fmt.Sprintf("%s %q: %v", e.Kind.id(), e.Arg, api.ErrNotFound)
	if len(e.Named) > 0 {
		noVMID := fmt.Sprintf("no %s has vmid %d", e.Kind.Kind, e.arg.vmid)
		switch {
		case e.arg.vmid == 0:
			noVMID = fmt.Sprintf("%q is not a valid vmid", e.Arg)
		case e.Other != nil:
			noVMID = fmt.Sprintf("vmid %d is a %s", e.Other.VMID, kindName(e.Other))
		}
		are := "is"
		if len(e.Named) > 1 {
			are = "are"
		}
		return fmt.Sprintf("%s (%s; %s %s named %q)", msg, noVMID,
			vmids(e.Named, func(g api.GuestSummary) string { return strconv.Itoa(g.VMID) }), are, e.Arg)
	}
	if e.Other == nil {
		switch {
		case e.arg.vmid > 0:
			msg += " (no guest has that vmid or that name)"
		case e.arg.digits && e.arg.rule == NumberOnly:
			msg += fmt.Sprintf(" (%q is not a valid vmid)", e.Arg)
		}
		return msg
	}
	if e.Other.VMID == e.arg.vmid {
		return fmt.Sprintf("%s (vmid %d is a %s)", msg, e.Other.VMID, kindName(e.Other))
	}
	return fmt.Sprintf("%s (%q is a %s, vmid %d)", msg, e.Arg, kindName(e.Other), e.Other.VMID)
}

func kindName(g *api.GuestSummary) string {
	if k, ok := GuestKindOf(g.Type); ok {
		return k.Kind
	}
	return g.Type + " guest"
}

func (e *GuestNotFoundError) Unwrap() error { return api.ErrNotFound }

// FindGuest finds the one guest of kind that arg means. A guest of the
// other kind never matches: a VM and a container may share a name
// (ADR-010 §1).
//
// The cluster list answers first. It lags a few seconds behind a
// create, so a miss is looked up in the configs of the rows still
// without a name (#116) and then in the nodes' own lists (#119). A
// number reads the nodes' lists before it is taken for a name: acting on
// the guest named 120 while vmid 120 exists would hit the wrong guest.
func FindGuest(ctx context.Context, c api.Client, kind GuestKind, arg GuestArg) (*Guest, error) {
	if arg.name == "" && arg.rule == NumberOnly {
		// It would match a guest that is still listed without a name.
		return nil, &GuestNotFoundError{Kind: kind, arg: arg}
	}
	log := verbose.FromContext(ctx)
	listed, err := c.ListGuests(ctx)
	if err != nil {
		return nil, err
	}
	onNodes := sync.OnceValues(func() ([]api.GuestSummary, error) {
		guests, err := api.GuestsOnNodes(ctx, c, kind.Type)
		if err != nil {
			return nil, fmt.Errorf("looking up %q: %w", arg.name, err)
		}
		return guests, nil
	})

	var other *api.GuestSummary
	if arg.vmid > 0 {
		owner := withVMID(listed, arg.vmid)
		if owner == nil {
			fresh, err := onNodes()
			if err != nil {
				return nil, err
			}
			owner = withVMID(fresh, arg.vmid)
		}
		if owner != nil && owner.Type == kind.Type {
			g := &Guest{GuestSummary: *owner, ByNumber: true}
			if kind.unnamed(owner) {
				// The name is only printed, so a failed read is no reason
				// to refuse the command.
				if named, err := readName(ctx, c, kind, owner); err == nil {
					g.GuestSummary = *named
				} else {
					log.Logf(verbose.LevelResolve, "vmid %d: name not read: %v", g.VMID, err)
				}
			}
			log.Logf(verbose.LevelResolve, "resolved %s vmid %d (%q) on node %s", kind.id(), g.VMID, g.Name, g.Node)
			return g, nil
		}
		other = owner
	}

	var matches []api.GuestSummary
	for _, g := range listed {
		switch {
		case g.Name != arg.name:
		case g.Type == kind.Type:
			matches = append(matches, g)
		case other == nil && (arg.declared == nil || *arg.declared == g.VMID):
			other = &g
		}
	}
	// With a declared vmid, a guest of the name that does not have it is
	// not the answer yet: the one that has it may not be listed so far.
	missing := func() bool {
		return len(matches) == 0 || arg.declared != nil && withVMID(matches, *arg.declared) == nil
	}
	if missing() {
		nameless, err := namelessByConfig(ctx, c, kind, listed, arg.name)
		if err != nil {
			return nil, err
		}
		matches = append(matches, nameless...)
	}
	if missing() {
		fresh, err := onNodes()
		if err != nil {
			return nil, err
		}
		for _, g := range fresh {
			if g.Name == arg.name && withVMID(matches, g.VMID) == nil {
				matches = append(matches, g)
			}
		}
	}
	slices.SortFunc(matches, func(a, b api.GuestSummary) int { return cmp.Compare(a.VMID, b.VMID) })
	if arg.digits && arg.rule == NumberOnly && len(matches) > 0 {
		if other != nil && other.VMID != arg.vmid {
			other = nil // the other kind's guest of that name is no better match
		}
		return nil, &GuestNotFoundError{Kind: kind, Arg: arg.name, Other: other, Named: matches, arg: arg}
	}
	if arg.declared != nil && len(matches) > 0 {
		g := withVMID(matches, *arg.declared)
		if g == nil {
			return nil, fmt.Errorf("%s %q matches %s, but the manifest declares spec.vmid %d",
				kind.id(), arg.name, vmidsAndNodes(matches), *arg.declared)
		}
		matches = []api.GuestSummary{*g}
	}
	switch len(matches) {
	case 0:
		log.Logf(verbose.LevelResolve, "no %s matches %q among %d cluster guests", kind.id(), arg.name, len(listed))
		return nil, &GuestNotFoundError{Kind: kind, Arg: arg.name, Other: other, arg: arg}
	case 1:
		log.Logf(verbose.LevelResolve, "resolved %s %q to vmid %d on node %s",
			kind.id(), arg.name, matches[0].VMID, matches[0].Node)
		return &Guest{GuestSummary: matches[0], ByNumber: arg.vmid > 0}, nil
	default:
		return nil, &AmbiguousGuestError{Kind: kind, Name: arg.name, Guests: matches}
	}
}

// RefreshGuest looks a resolved guest up again by its vmid, for a command
// that has looked up or worked on other guests since. It returns the
// guest where it is now, and an error if the vmid no longer belongs to
// the same name and kind. The name is read from the config: the cluster
// list can go on showing the name of a deleted guest whose vmid was
// reused.
func RefreshGuest(ctx context.Context, c api.Client, kind GuestKind, g *Guest) (*Guest, error) {
	listed, err := c.ListGuests(ctx)
	if err != nil {
		return nil, err
	}
	now := withVMID(listed, g.VMID)
	if now == nil {
		fresh, err := api.GuestsOnNodes(ctx, c, kind.Type)
		if err != nil {
			return nil, fmt.Errorf("looking up vmid %d again: %w", g.VMID, err)
		}
		now = withVMID(fresh, g.VMID)
	}
	if now != nil && now.Type == kind.Type {
		now.Name = "" // what is left if the config has no name
		if now, err = readName(ctx, c, kind, now); err != nil {
			return nil, err
		}
		if now.Name == g.Name || kind.unnamed(now) && kind.unnamed(&g.GuestSummary) {
			now.Name = g.Name
			return &Guest{GuestSummary: *now, ByNumber: g.ByNumber}, nil
		}
	}
	return nil, fmt.Errorf("vmid %d is no longer %s %q: it changed after pvectl looked it up, so nothing was done to it",
		g.VMID, kind.id(), g.displayName())
}

// FindManifestGuest is FindGuest for a name a manifest declares, where
// spec.vmid settles an ambiguous name.
func FindManifestGuest(ctx context.Context, c api.Client, kind GuestKind, name string) (*api.GuestSummary, error) {
	g, err := FindGuest(ctx, c, kind, GuestNamed(name))
	if ambiguous, ok := errors.AsType[*AmbiguousGuestError](err); ok {
		return nil, fmt.Errorf("%v; identify it by spec.vmid: %w", ambiguous, api.ErrAmbiguousName)
	}
	if err != nil {
		return nil, err
	}
	return &g.GuestSummary, nil
}

func withVMID(guests []api.GuestSummary, vmid int) *api.GuestSummary {
	for i := range guests {
		if guests[i].VMID == vmid {
			return &guests[i]
		}
	}
	return nil
}

// namelessByConfig returns the guests of kind whose cluster row has no
// name yet but whose config names them name. A guest created moments
// ago is listed without a name until pvestatd catches up (#116). A row
// whose guest is gone by the time its config is read is skipped.
func namelessByConfig(ctx context.Context, c api.Client, kind GuestKind, guests []api.GuestSummary, name string) ([]api.GuestSummary, error) {
	var matches []api.GuestSummary
	for i := range guests {
		if guests[i].Name != "" || guests[i].Type != kind.Type {
			continue
		}
		named, err := NameFromConfig(ctx, c, kind, &guests[i], name)
		switch {
		case errors.Is(err, api.ErrNotFound):
			continue
		case err != nil:
			return nil, err
		}
		if named.Name == name {
			matches = append(matches, *named)
		}
	}
	return matches, nil
}

// NameFromConfig names a guest by its config when the cluster row does
// not carry want. pvestatd refreshes /cluster/resources only every few
// seconds, so a guest created moments ago is listed without a name
// (#111) or under Proxmox's placeholder, "VM <vmid>" or "CT<vmid>"
// (#127); its config is not behind. A row named want, and a guest of
// another kind, are returned as they are, without the extra GET, and so
// is the row of a config that has no name.
func NameFromConfig(ctx context.Context, c api.Client, kind GuestKind, owner *api.GuestSummary, want string) (*api.GuestSummary, error) {
	if owner.Name == want || owner.Type != kind.Type {
		return owner, nil
	}
	return readName(ctx, c, kind, owner)
}

// readName returns owner under the name its config has, if it has one.
func readName(ctx context.Context, c api.Client, kind GuestKind, owner *api.GuestSummary) (*api.GuestSummary, error) {
	read := c.QemuConfig
	if kind.Type == LinuxContainer.Type {
		read = c.LxcConfig
	}
	cfg, err := read(ctx, &api.GuestRef{VMID: owner.VMID, Node: owner.Node, Type: owner.Type})
	if err != nil {
		return nil, err
	}
	configName, _ := cfg[kind.nameKey].(string)
	if configName == "" {
		return owner, nil
	}
	named := *owner
	named.Name = configName
	return &named, nil
}
