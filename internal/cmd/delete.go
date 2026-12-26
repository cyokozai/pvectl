package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/config"
	"github.com/cyokozai/pvectl/internal/resource"
	"github.com/cyokozai/pvectl/internal/runtime"
)

func newDeleteCmd(f *cliopt.Factory, reg *resource.Registry) *cobra.Command {
	var filenames []string
	cmd := &cobra.Command{
		Use:   "delete (TYPE NAME|VMID... | -f FILENAME)",
		Short: "Delete resources by name, vmid, or manifest",
		Long: "Delete resources by name, vmid, or manifest.\n\n" + vmidOnlyHelp + `

With -f, metadata.name is always a name. If the manifest has a spec.vmid,
only the guest that has both is deleted. Nothing is deleted unless every
manifest and every argument matches one guest.`,
		Example: `  pvectl delete vm web-server
  pvectl delete vm 120
  pvectl delete -f vm.yaml`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var targets []guestTarget
			switch {
			case len(filenames) > 0 && len(args) > 0:
				return errors.New("use either -f or TYPE NAME|VMID, not both")
			case len(filenames) > 0:
				objs, err := runtime.DecodeFiles(filenames)
				if err != nil {
					return err
				}
				for _, obj := range objs {
					target, err := deleteTarget(reg, obj)
					if err != nil {
						return err
					}
					targets = append(targets, target)
				}
			case len(args) < 2:
				return errors.New("specify TYPE NAME|VMID... or -f FILENAME")
			default:
				h, err := reg.Lookup(args[0])
				if err != nil {
					return err
				}
				deleter, err := asDeleter(h)
				if err != nil {
					return err
				}
				targets = targetsOf(deleter, args[1:], resource.NumberOnly, deleter.Delete)
			}

			client, err := f.Client(cmd.Context())
			if err != nil {
				return err
			}
			return forEachGuest(cmd, f, client, reg, targets, "delete", "deleted")
		},
	}
	cmd.Flags().StringArrayVarP(&filenames, "filename", "f", nil,
		"manifest file, directory, or - for stdin (repeatable)")
	return cmd
}

// deleteTarget reads which guest a manifest names. Of the spec only vmid
// is checked: a delete does not use the rest.
func deleteTarget(reg *resource.Registry, obj *runtime.Unstructured) (guestTarget, error) {
	h, err := reg.ForObject(obj)
	if err != nil {
		return guestTarget{}, err
	}
	deleter, err := asDeleter(h)
	if err != nil {
		return guestTarget{}, err
	}
	if obj.Metadata.Name == "" {
		return guestTarget{}, fmt.Errorf("%s: metadata.name is required", obj.Source)
	}
	var spec struct {
		VMID *int `yaml:"vmid"`
	}
	if err := obj.Spec.Decode(&spec); err != nil {
		return guestTarget{}, fmt.Errorf("%s: spec.vmid cannot be read: %w", obj.Source, config.WithoutValues(err))
	}
	return guestTarget{h: deleter, arg: resource.GuestDeclared(obj.Metadata.Name, spec.VMID), act: deleter.Delete}, nil
}

// asDeleter narrows a handler to the optional delete capability.
func asDeleter(h resource.Handler) (resource.Deleter, error) {
	deleter, ok := h.(resource.Deleter)
	if !ok {
		return nil, unsupported(h, "delete")
	}
	return deleter, nil
}
