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
only the guest that has both is deleted. A manifest with an unknown field,
an invalid value, or a spec.vmid with no value is refused. What only a
create needs may be missing: cores and memory of a VM, osTemplate of a
container. Nothing is deleted unless every manifest and every argument
matches one guest.`,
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
				if _, misshapen := errors.AsType[*yaml.TypeError](err); misshapen {
					return withoutManifestHint(f, "TYPE", err)
				}
				if err != nil {
					return err
				}
				for _, obj := range objs {
					target, err := deleteTarget(f, reg, obj)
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
// checked as in an apply to a guest that exists, although a delete uses
// only vmid: with a misspelled spec.vmid, the name alone could pick
// another guest.
func deleteTarget(f *cliopt.Factory, reg *resource.Registry, obj *runtime.Unstructured) (guestTarget, error) {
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
	vmid, err := declaredVMID(obj)
	if err == nil {
		err = validateManifest(deleter, obj)
	}
	if err != nil {
		return guestTarget{}, withoutManifestHint(f, deleter.GuestKind().Arg, err)
	}
	return guestTarget{h: deleter, arg: resource.GuestDeclared(obj.Metadata.Name, vmid), act: deleter.Delete}, nil
}

// declaredVMID is the manifest's spec.vmid, nil if it has none. A
// spec.vmid with no value is an error: whoever wrote the line, or the
// template that filled it, meant one guest.
func declaredVMID(obj *runtime.Unstructured) (*int, error) {
	var spec struct {
		VMID yaml.Node `yaml:"vmid"`
	}
	var vmid *int
	err := obj.Spec.Decode(&spec)
	if err == nil {
		err = spec.VMID.Decode(&vmid)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: spec.vmid cannot be read: %w", obj.Source, config.WithoutValues(err))
	}
	if vmid == nil && !spec.VMID.IsZero() {
		return nil, fmt.Errorf("%s: spec.vmid has no value; fill it in, or remove the line to delete by metadata.name alone", obj.Source)
	}
	return vmid, nil
}

// withoutManifestHint adds to a refused manifest how to delete its guest
// all the same.
func withoutManifestHint(f *cliopt.Factory, typeArg string, err error) error {
	return fmt.Errorf("%w\n  hint: a guest can be deleted without its manifest, by its vmid: %s",
		err, resource.CommandLine(globalArgs(f), []string{"delete", typeArg, "VMID"}))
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
