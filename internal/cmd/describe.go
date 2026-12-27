package cmd

import (
	"github.com/spf13/cobra"

	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/resource"
)

func newDescribeCmd(f *cliopt.Factory, reg *resource.Registry) *cobra.Command {
	return &cobra.Command{
		Use:   "describe TYPE NAME|VMID...",
		Short: "Show detailed information about resources",
		Long:  "Show detailed information about resources.\n\n" + vmidHelp,
		Example: `  pvectl describe vm web-server
  pvectl describe vm 120`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			h, err := reg.Lookup(args[0])
			if err != nil {
				return err
			}
			client, err := f.Client(cmd.Context())
			if err != nil {
				return err
			}
			switch h := h.(type) {
			case resource.GuestHandler:
				for _, t := range findGuests(cmd.Context(), client, reg, targetsOf(h, args[1:], resource.NumberOrName, nil), guestCommand{f: f, verb: "describe"}) {
					guest, err := t.current(cmd.Context(), client)
					if err != nil {
						return err
					}
					if err := h.Describe(cmd.Context(), client, guest, cmd.OutOrStdout()); err != nil {
						return err
					}
				}
				return nil
			case resource.NameReader:
				for _, name := range args[1:] {
					if err := h.Describe(cmd.Context(), client, name, cmd.OutOrStdout()); err != nil {
						return err
					}
				}
				return nil
			default:
				return unsupported(h, "describe")
			}
		},
	}
}
