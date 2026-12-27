// Package resource defines the handler contract every Proxmox VE
// resource kind implements, and the registry the generic verbs
// (get/describe/apply/diff/delete/...) dispatch through. Adding a new
// kind to pvectl means implementing Handler and registering it — the
// verb commands need no changes.
package resource

import (
	"context"
	"io"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/diff"
	"github.com/cyokozai/pvectl/internal/printer"
	"github.com/cyokozai/pvectl/internal/runtime"
)

// ReadOptions tune Get and List.
type ReadOptions struct {
	// Detail asks for what the cluster list does not carry: each
	// guest's config and its network as seen from inside (guest agent,
	// or /interfaces for a container). It costs up to two calls per
	// guest, made in parallel, so the commands set it only for the
	// outputs that show the result: -o wide, yaml and json (ADR-009 §4).
	Detail bool
	// RequireConfig is set by the outputs that print spec (yaml, json),
	// which apply reads back. A guest whose config cannot be read then
	// fails the call instead of falling back to a spec built from the
	// cluster list, which would be wrong (maxcpu as cores, no disks or
	// NICs) and would change the guest if applied. The tables leave it
	// off: they show the reason in the row and go on. List leaves out a
	// guest the cluster list does not have, and says so through Warn.
	RequireConfig bool
	// Warn reports what a successful read left out.
	Warn func(msg string)
	// Concurrency bounds the parallel per-guest reads. Zero means
	// DefaultConcurrency.
	Concurrency int
	// Table is set by the table outputs (the default and -o wide). A
	// handler may then show a part of the cluster it could not read as a
	// row that names the reason (a node whose storages were refused);
	// -o name, yaml and json have no place for such a row and fail
	// instead.
	Table bool
}

// DryRunMode selects how much of an apply actually happens.
type DryRunMode string

// Dry-run modes, mirroring kubectl.
const (
	DryRunNone   DryRunMode = ""       // mutate normally
	DryRunClient DryRunMode = "client" // validate/convert only, no API calls
	DryRunServer DryRunMode = "server" // read live state and diff, no writes
)

// Action says what apply did (or would do, under dry-run).
type Action string

// Apply outcomes.
const (
	ActionCreated    Action = "created"
	ActionConfigured Action = "configured"
	ActionUnchanged  Action = "unchanged"
	// ActionValidated is reported by client-side dry-runs, which never
	// contact the server and so cannot know created vs configured.
	ActionValidated Action = "validated"
)

// ApplyOptions tune a single apply operation.
type ApplyOptions struct {
	DryRun DryRunMode
}

// ApplyResult reports what apply decided for one object.
type ApplyResult struct {
	Action Action
	Name   string
	// Diff carries the changed keys when Action is ActionConfigured.
	Diff *diff.Result
	// Warnings are non-fatal notes (e.g. create-only fields ignored on
	// update) the command prints to stderr.
	Warnings []string
}

// Handler is what every resource kind must implement, with either
// NameReader or GuestHandler for the verbs that take a NAME. Kinds that
// cannot be declared (a node exists whether or not a manifest says so)
// stop there; writing verbs come from the optional capability interfaces
// below (ADR-006).
type Handler interface {
	// GVK is the manifest type identity, e.g.
	// {Group: "pve.io", Version: "v1alpha1", Kind: "VirtualMachine"}.
	GVK() runtime.GVK
	// Aliases are the names accepted on the command line (all lowercase),
	// e.g. "vm", "vms", "virtualmachine", "virtualmachines".
	Aliases() []string
	// Columns describes the table output for this kind.
	Columns(wide bool) []printer.Column

	List(ctx context.Context, c api.Client, opts ReadOptions) ([]printer.Object, error)
}

// NameReader is implemented by kinds whose objects are found by name
// alone (Node, Storage).
type NameReader interface {
	Get(ctx context.Context, c api.Client, name string, opts ReadOptions) (printer.Object, error)
	Describe(ctx context.Context, c api.Client, name string, w io.Writer) error
}

// GuestHandler is implemented by the guest kinds. Guests can share a
// name, so a command resolves each argument with FindGuest, and the
// handler acts on the guest that was found.
type GuestHandler interface {
	Handler
	GuestKind() GuestKind
	Get(ctx context.Context, c api.Client, g *Guest, opts ReadOptions) (printer.Object, error)
	Describe(ctx context.Context, c api.Client, g *Guest, w io.Writer) error
}

// MultiGetter is implemented by kinds whose name is not unique in the
// cluster: a storage is seen, under one name, by every node that has it.
// "pvectl get KIND NAME" then prints every object with that name
// instead of the one Get returns.
type MultiGetter interface {
	GetAll(ctx context.Context, c api.Client, name string, opts ReadOptions) ([]printer.Object, error)
}

// ManifestValidator checks a manifest by itself: the fields and values
// that every apply requires, whatever the cluster holds. It calls no API
// and reads no file that the manifest names.
type ManifestValidator interface {
	ValidateManifest(obj *runtime.Unstructured) error
}

// Applier is implemented by kinds that can be declared in a manifest,
// i.e. that support "pvectl apply" and "pvectl diff".
type Applier interface {
	ManifestValidator
	Apply(ctx context.Context, c api.Client, obj *runtime.Unstructured, opts ApplyOptions) (*ApplyResult, error)
	Diff(ctx context.Context, c api.Client, obj *runtime.Unstructured) (*diff.Result, error)
}

// Deleter is implemented by kinds that support "pvectl delete".
type Deleter interface {
	GuestHandler
	ManifestValidator
	Delete(ctx context.Context, c api.Client, g *Guest) error
}

// Starter is implemented by kinds that support "pvectl start <kind> <name>".
type Starter interface {
	GuestHandler
	Start(ctx context.Context, c api.Client, g *Guest) error
}

// Stopper is implemented by kinds that support "pvectl stop <kind> <name>".
type Stopper interface {
	GuestHandler
	Stop(ctx context.Context, c api.Client, g *Guest) error
}
