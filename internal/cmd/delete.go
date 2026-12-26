package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/resource"
	"github.com/cyokozai/pvectl/internal/runtime"
)

func newDeleteCmd(f *cliopt.Factory, reg *resource.Registry) *cobra.Command {
	var filenames []string
	cmd := &cobra.Command{
		Use:   "delete (TYPE NAME|VMID... | -f FILENAME)",
		Short: "Delete resources by name, vmid, or manifest",
		Long: "Delete resources by name, vmid, or manifest.\n\n" + vmidHelp + `

With -f, metadata.name is always a name.`,
		Example: `  pvectl delete vm web-server
  pvectl delete vm 120
  pvectl delete -f vm.yaml`,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := f.Client(cmd.Context())
			if err != nil {
				return err
			}

			if len(filenames) > 0 {
				if len(args) > 0 {
					return errors.New("use either -f or TYPE NAME|VMID, not both")
				}
				objs, err := runtime.DecodeFiles(filenames)
				if err != nil {
					return err
				}
				for _, obj := range objs {
					h, err := reg.ForObject(obj)
					if err != nil {
						return err
					}
					deleter, err := asDeleter(h)
					if err != nil {
						return err
					}
					guest, err := findGuest(cmd.Context(), client, reg, deleter.GuestKind(),
						resource.GuestNamed(obj.Metadata.Name), guestCommand{verb: "delete"})
					if err != nil {
						return err
					}
					if err := deleter.Delete(cmd.Context(), client, guest); err != nil {
						return err
					}
					fmt.Fprintf(cmd.OutOrStdout(), "%s deleted\n", resourceID(h, obj.Metadata.Name))
				}
				return nil
			}

			if len(args) < 2 {
				return errors.New("specify TYPE NAME|VMID... or -f FILENAME")
			}
			h, err := reg.Lookup(args[0])
			if err != nil {
				return err
			}
			deleter, err := asDeleter(h)
			if err != nil {
				return err
			}
			return forEachGuest(cmd, client, reg, deleter, args[1:], "delete", "deleted", deleter.Delete)
		},
	}
	cmd.Flags().StringArrayVarP(&filenames, "filename", "f", nil,
		"manifest file, directory, or - for stdin (repeatable)")
	return cmd
}

// asDeleter narrows a handler to the optional delete capability.
func asDeleter(h resource.Handler) (resource.Deleter, error) {
	deleter, ok := h.(resource.Deleter)
	if !ok {
		return nil, unsupported(h, "delete")
	}
	return deleter, nil
}
