package cmd

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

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
only the guest that has both is deleted. A manifest with an unknown field
or an invalid value is refused, as apply does. Nothing is deleted unless
every manifest and every argument matches one guest.`,
		Example: `  pvectl delete vm web-server
  pvectl delete vm 120
  pvectl delete -f vm.yaml`,
		RunE: func(cmd *cobra.Command, args []string) error {
			var targets []guestTarget
			switch {
			case len(filenames) > 0 && len(args) > 0:
				return errors.New("use either -f or TYPE NAME|VMID, not both")
			case len(filenames) > 0:
				objs, err := decodeManifests(filenames)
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

// deleteTarget reads which guest a manifest names. The whole spec is
// checked as apply does, although a delete uses only vmid: with a
// misspelled spec.vmid, the name alone could pick another guest.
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
	if err := validateManifest(deleter, obj); err != nil {
		return guestTarget{}, err
	}
	return guestTarget{h: deleter, arg: resource.GuestDeclared(obj.Metadata.Name, spec.VMID), act: deleter.Delete}, nil
}

// validateManifest is the kind's own check, with an error that quotes no
// value of a spec that does not decode.
func validateManifest(v resource.ManifestValidator, obj *runtime.Unstructured) error {
	err := v.ValidateManifest(obj)
	invalid, ok := errors.AsType[*runtime.InvalidSpecError](err)
	if !ok {
		return err
	}
	problem := invalid.Err
	if errors.Is(problem, io.EOF) {
		return fmt.Errorf("%s: invalid spec for %s: the spec is empty", invalid.Source, invalid.Kind)
	}
	if typeErr, ok := errors.AsType[*yaml.TypeError](problem); ok {
		// The lines are not those of the file.
		unnumbered := &yaml.TypeError{}
		for _, e := range typeErr.Errors {
			_, detail, _ := strings.Cut(e, ": ")
			unnumbered.Errors = append(unnumbered.Errors, detail)
		}
		problem = unnumbered
	}
	return fmt.Errorf("%s: invalid spec for %s: %w (for details, run apply --dry-run=client on it)",
		invalid.Source, invalid.Kind, config.WithoutValues(problem))
}

// asDeleter narrows a handler to the optional delete capability.
func asDeleter(h resource.Handler) (resource.Deleter, error) {
	deleter, ok := h.(resource.Deleter)
	if !ok {
		return nil, unsupported(h, "delete")
	}
	return deleter, nil
}
