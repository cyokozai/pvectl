package cmd

import (
	"context"
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/printer"
	"github.com/cyokozai/pvectl/internal/resource"
)

func newGetCmd(f *cliopt.Factory, reg *resource.Registry) *cobra.Command {
	return &cobra.Command{
		Use:   "get TYPE [NAME|VMID...]",
		Short: "Display one or many resources",
		Long:  "Display one or many resources.\n\n" + vmidHelp,
		Example: `  pvectl get vm
  pvectl get vm web-server -o yaml
  pvectl get vm 120
  pvectl get vms -o wide`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				// Like kubectl: name the types and exit non-zero, without
				// reading the config or calling the API (#79).
				return fmt.Errorf("you must specify the type of resource to get; the types are:\n\n%s\nexample: pvectl get vm",
					reg.KindTable())
			}
			h, err := reg.Lookup(args[0])
			if err != nil {
				return err
			}
			format, err := printer.ParseFormat(f.Output)
			if err != nil {
				return err
			}
			client, err := f.Client(cmd.Context())
			if err != nil {
				return err
			}

			// Only the outputs that show per-guest detail pay for it: the
			// default table and -o name read only the guest lists (ADR-009 §4).
			opts := resource.ReadOptions{
				Detail:        format == printer.FormatWide || format == printer.FormatYAML || format == printer.FormatJSON,
				RequireConfig: format == printer.FormatYAML || format == printer.FormatJSON,
				Table:         format == printer.FormatTable || format == printer.FormatWide,
				Warn:          func(msg string) { fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s\n", msg) },
			}
			var objs []printer.Object
			if len(args) == 1 {
				objs, err = h.List(cmd.Context(), client, opts)
				if err != nil {
					return err
				}
			} else {
				objs, err = getNamed(cmd.Context(), f, client, reg, h, args[1:], opts)
				if err != nil {
					return err
				}
			}
			return printer.Print(cmd.OutOrStdout(), format, objs, h.Columns(format == printer.FormatWide))
		},
	}
}

// getNamed reads the objects the arguments name, in parallel (#96), in
// the order given. The first argument that fails, in that order, fails
// the command.
func getNamed(ctx context.Context, f *cliopt.Factory, c api.Client, reg *resource.Registry, h resource.Handler, args []string, opts resource.ReadOptions) ([]printer.Object, error) {
	read := func(n int, get func(ctx context.Context, i int) ([]printer.Object, error)) ([]printer.Object, error) {
		found := make([][]printer.Object, n)
		errs := make([]error, n)
		resource.ForEach(ctx, n, opts.Concurrency, func(ctx context.Context, i int) {
			found[i], errs[i] = get(ctx, i)
		})
		for _, err := range errs {
			if err != nil {
				return nil, err
			}
		}
		return slices.Concat(found...), nil
	}
	switch h := h.(type) {
	case resource.GuestHandler:
		guests := findGuests(ctx, c, reg, targetsOf(h, args, resource.NumberOrName, nil), guestCommand{f: f, verb: "get"})
		return read(len(guests), func(ctx context.Context, i int) ([]printer.Object, error) {
			if guests[i].err != nil {
				return nil, guests[i].err
			}
			obj, err := h.Get(ctx, c, guests[i].Guest, opts)
			return []printer.Object{obj}, err
		})
	case resource.MultiGetter:
		// A name that repeats across nodes (Storage) gives every object
		// with it.
		return read(len(args), func(ctx context.Context, i int) ([]printer.Object, error) {
			return h.GetAll(ctx, c, args[i], opts)
		})
	case resource.NameReader:
		return read(len(args), func(ctx context.Context, i int) ([]printer.Object, error) {
			obj, err := h.Get(ctx, c, args[i], opts)
			return []printer.Object{obj}, err
		})
	default:
		return nil, unsupported(h, "get")
	}
}
