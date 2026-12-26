package cmd

import (
	"github.com/spf13/cobra"

	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/resource"
)

func newStartCmd(f *cliopt.Factory, reg *resource.Registry) *cobra.Command {
	return &cobra.Command{
		Use:   "start TYPE NAME|VMID...",
		Short: "Start resources",
		Long:  "Start resources.\n\n" + vmidOnlyHelp,
		Example: `  pvectl start vm web-server
  pvectl start vm 120`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			h, err := reg.Lookup(args[0])
			if err != nil {
				return err
			}
			starter, ok := h.(resource.Starter)
			if !ok {
				return unsupported(h, "start")
			}
			client, err := f.Client(cmd.Context())
			if err != nil {
				return err
			}
			return forEachGuest(cmd, f, client, reg, targetsOf(starter, args[1:], resource.NumberOnly, starter.Start), "start", "started")
		},
	}
}

func newStopCmd(f *cliopt.Factory, reg *resource.Registry) *cobra.Command {
	return &cobra.Command{
		Use:   "stop TYPE NAME|VMID...",
		Short: "Stop resources",
		Long:  "Stop resources.\n\n" + vmidOnlyHelp,
		Example: `  pvectl stop vm web-server
  pvectl stop vm 120`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			h, err := reg.Lookup(args[0])
			if err != nil {
				return err
			}
			stopper, ok := h.(resource.Stopper)
			if !ok {
				return unsupported(h, "stop")
			}
			client, err := f.Client(cmd.Context())
			if err != nil {
				return err
			}
			return forEachGuest(cmd, f, client, reg, targetsOf(stopper, args[1:], resource.NumberOnly, stopper.Stop), "stop", "stopped")
		},
	}
}
