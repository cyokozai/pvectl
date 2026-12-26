package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/resource"
)

func newMigrateCmd(f *cliopt.Factory, reg *resource.Registry) *cobra.Command {
	var target string
	var online bool

	cmd := &cobra.Command{
		Use:   "migrate TYPE NAME|VMID --to NODE",
		Short: "Move a guest to another node",
		Long: `migrate moves a guest to another Proxmox VE node and waits for the task
to finish.

TYPE picks the kind of guest, and NAME is looked up among guests of that
kind only: a VM and an LXC container may share a name, and a guest of
another kind is refused with the TYPE that reaches it.

` + vmidOnlyHelp + `

LXC containers migrate only while stopped: --online is rejected for them,
and a running container must be stopped with "pvectl stop" first.

This is the only pvectl verb that migrates. apply never does: when a
manifest's spec.targetNode disagrees with the node the guest actually
runs on, apply reports an error instead of moving it. Migration is a
one-off operation, so it leaves no trace in any manifest.`,
		Example: `  pvectl migrate vm web-server --to pve2
  pvectl migrate vm 120 --to pve2
  pvectl migrate vm web-server --to pve2 --online`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			h, err := reg.Lookup(args[0])
			if err != nil {
				return err
			}
			gh, err := asGuestHandler(h)
			if err != nil {
				return err
			}

			run := guestCommand{f: f, verb: "migrate", tail: []string{"--to", target}}
			if online {
				run.vmTail = []string{"--online"}
			}
			client, err := f.Client(cmd.Context())
			if err != nil {
				return err
			}
			guest, err := findGuest(cmd.Context(), client, reg, gh.GuestKind(), resource.ParseGuestArg(args[1], resource.NumberOnly),
				run)
			if err != nil {
				return err
			}
			ref := summaryRef(&guest.GuestSummary)
			if ref.Node == target {
				fmt.Fprintf(cmd.OutOrStdout(), "%s already on node %s\n", resourceID(h, guest.Label()), target)
				return nil
			}
			if ref.Type == "lxc" {
				if err := checkContainerMigratable(f, guest, online); err != nil {
					return err
				}
			}

			if err := client.MigrateGuest(cmd.Context(), ref, target, online); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s migrated from %s to %s\n", resourceID(h, guest.Label()), ref.Node, target)
			return nil
		},
	}

	cmd.Flags().StringVar(&target, "to", "", "node to move the guest to (required)")
	cmd.Flags().BoolVar(&online, "online", false,
		"live-migrate a running guest instead of requiring it to be stopped first")
	_ = cmd.MarkFlagRequired("to")
	return cmd
}

// checkContainerMigratable admits only an offline move of a stopped LXC
// container. Proxmox cannot live-migrate a container, and its "restart"
// mode would stop the workload behind the user's back, so pvectl asks
// for an explicit stop instead. The hint names one TYPE ("lxc"), not
// whatever alias the user typed. guest is the row the argument resolved
// to, so its status is as fresh as the resolution.
func checkContainerMigratable(f *cliopt.Factory, guest *resource.Guest, online bool) error {
	stopHint := fmt.Sprintf("stop it first with `%s`, then migrate it offline",
		guestCommand{f: f, verb: "stop"}.with(resource.LinuxContainer, guest.VMID))
	if online {
		return fmt.Errorf("%s is an LXC container and cannot be live-migrated (--online); %s", guest, stopHint)
	}
	if guest.Status != "stopped" {
		return fmt.Errorf("%s is an LXC container and is %s; containers migrate only while stopped: %s",
			guest, guest.Status, stopHint)
	}
	return nil
}
