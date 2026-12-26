package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/printer"
	"github.com/cyokozai/pvectl/internal/resource"
)

func newGetCmd(f *cliopt.Factory, reg *resource.Registry) *cobra.Command {
	return &cobra.Command{
		Use:   "get TYPE [NAME...]",
		Short: "Display one or many resources",
		Example: `  pvectl get vm
  pvectl get vm web-server -o yaml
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
				// Names are read in parallel (#96) and printed in the
				// order given; the first failing name, in that order,
				// fails the command as before.
				//
				// A kind whose names repeat across nodes (Storage) returns
				// every object with the name; they print in its order.
				names := args[1:]
				found := make([][]printer.Object, len(names))
				errs := make([]error, len(names))
				multi, isMulti := h.(resource.MultiGetter)
				resource.ForEach(cmd.Context(), len(names), opts.Concurrency, func(ctx context.Context, i int) {
					if isMulti {
						found[i], errs[i] = multi.GetAll(ctx, client, names[i], opts)
						return
					}
					var obj printer.Object
					obj, errs[i] = h.Get(ctx, client, names[i], opts)
					found[i] = []printer.Object{obj}
				})
				for _, err := range errs {
					if err != nil {
						return err
					}
				}
				for _, group := range found {
					objs = append(objs, group...)
				}
			}
			return printer.Print(cmd.OutOrStdout(), format, objs, h.Columns(format == printer.FormatWide))
		},
	}
}
