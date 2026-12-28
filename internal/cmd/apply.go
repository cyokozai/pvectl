package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/cliopt"
	"github.com/cyokozai/pvectl/internal/diff"
	"github.com/cyokozai/pvectl/internal/resource"
	"github.com/cyokozai/pvectl/internal/runtime"
	"github.com/cyokozai/pvectl/internal/verbose"
)

func newApplyCmd(f *cliopt.Factory, reg *resource.Registry) *cobra.Command {
	var (
		filenames []string
		dryRun    string
	)
	cmd := &cobra.Command{
		Use:   "apply -f FILENAME",
		Short: "Apply a configuration to resources by file (idempotent)",
		Long: `Apply creates resources that do not exist and updates the ones that do,
comparing only the fields the manifest declares. Re-running apply on an
unchanged manifest is a no-op. Every Proxmox task is awaited.
A manifest that has a spec.vmid with no value is refused.`,
		Example: `  pvectl apply -f vm.yaml
  pvectl apply -f vm1.yaml -f vm2.yaml
  pvectl apply -f manifests/
  cat vm.yaml | pvectl apply -f -
  pvectl apply -f vm.yaml --dry-run=server`,
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := parseDryRun(dryRun)
			if err != nil {
				return err
			}
			objs, err := decodeManifests(filenames)
			if err != nil {
				return err
			}

			var client api.Client
			if opts.DryRun != resource.DryRunClient {
				if client, err = f.Client(cmd.Context()); err != nil {
					return err
				}
			}

			// kubectl behavior: keep going per document, aggregate failures.
			failed := 0
			for _, obj := range objs {
				if err := applyOne(cmd, f, reg, client, obj, opts); err != nil {
					failed++
					fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", err)
				}
			}
			if failed > 0 {
				return &ExitError{Code: 1, Err: fmt.Errorf("%d of %d objects failed to apply", failed, len(objs))}
			}
			return nil
		},
	}
	cmd.Flags().StringArrayVarP(&filenames, "filename", "f", nil,
		"manifest file, directory, or - for stdin (repeatable)")
	cmd.Flags().StringVar(&dryRun, "dry-run", "",
		`"client" validates locally without contacting the server; "server" reads live state and reports the would-be action without writing`)
	_ = cmd.MarkFlagRequired("filename")
	return cmd
}

// decodeManifests reads the documents given to apply -f and delete -f.
func decodeManifests(filenames []string) ([]*runtime.Unstructured, error) {
	objs, err := runtime.DecodeFiles(filenames)
	if err != nil {
		return nil, err
	}
	if len(objs) == 0 {
		return nil, errors.New("no objects found in the given files")
	}
	return objs, nil
}

// refuseEmptyVMID is an error if the manifest has a spec.vmid with no
// value, or with an empty text: whoever wrote the line, or the template
// that filled it, meant one guest, and the name alone could mean another.
// A spec that cannot be read is left to the decoding that follows.
func refuseEmptyVMID(obj *runtime.Unstructured, verb string) error {
	var spec struct {
		VMID yaml.Node `yaml:"vmid"`
	}
	if err := obj.Spec.Decode(&spec); err != nil || spec.VMID.IsZero() {
		return nil
	}
	var vmid any
	if err := spec.VMID.Decode(&vmid); err != nil || vmid != nil && vmid != "" {
		return nil
	}
	return fmt.Errorf("%s: spec.vmid has no value; fill it in, or remove the line to %s by metadata.name alone", obj.Source, verb)
}

func applyOne(cmd *cobra.Command, f *cliopt.Factory, reg *resource.Registry, client api.Client, obj *runtime.Unstructured, opts resource.ApplyOptions) error {
	h, err := reg.ForObject(obj)
	if err != nil {
		return err
	}
	applier, ok := h.(resource.Applier)
	if !ok {
		return unsupported(h, "apply")
	}
	if err := refuseEmptyVMID(obj, "apply"); err != nil {
		return err
	}
	res, err := applier.Apply(cmd.Context(), client, obj, opts)
	if err != nil {
		return withGlobalArgs(f, err)
	}
	logPlan(f.Logger(), resourceID(h, obj.Metadata.Name), string(res.Action), res.Diff)
	for _, w := range res.Warnings {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s: %s\n", resourceID(h, res.Name), w)
	}
	suffix := ""
	switch opts.DryRun {
	case resource.DryRunClient:
		suffix = " (client dry run)"
	case resource.DryRunServer:
		suffix = " (server dry run)"
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s %s%s\n", resourceID(h, res.Name), res.Action, suffix)
	return nil
}

func parseDryRun(s string) (resource.ApplyOptions, error) {
	switch s {
	case "":
		return resource.ApplyOptions{}, nil
	case "client":
		return resource.ApplyOptions{DryRun: resource.DryRunClient}, nil
	case "server":
		return resource.ApplyOptions{DryRun: resource.DryRunServer}, nil
	default:
		return resource.ApplyOptions{}, fmt.Errorf("invalid --dry-run value %q (use client or server)", s)
	}
}

// resourceID renders the kubectl-style "virtualmachine/web-server" id.
func resourceID(h resource.Handler, name string) string {
	return fmt.Sprintf("%s/%s", strings.ToLower(h.GVK().Kind), name)
}

// logPlan reports what apply or diff decided for one object at -v=3:
// the action and the managed keys judged to differ.
//
// Keys only, never values. A diff entry can carry a cloud-init password
// or an ssh key, and -v=3 is below the level at which a user has asked
// to see request bodies at all.
func logPlan(log *verbose.Logger, id, action string, d *diff.Result) {
	if !log.Enabled(verbose.LevelPlan) {
		return
	}
	if d == nil {
		// A create, or a client-side dry run: there was no live config
		// to compare against, so "no key differs" would be a lie.
		log.Logf(verbose.LevelPlan, "%s: %s", id, action)
		return
	}
	if d.Empty() {
		log.Logf(verbose.LevelPlan, "%s: %s, no managed key differs", id, action)
		return
	}
	keys := make([]string, len(d.Entries))
	for i, e := range d.Entries {
		keys[i] = e.Key
	}
	log.Logf(verbose.LevelPlan, "%s: %s, changed keys: %s", id, action, strings.Join(keys, ", "))
}
