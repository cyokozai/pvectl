package vm

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/diff"
	"github.com/cyokozai/pvectl/internal/pubkeyfile"
	"github.com/cyokozai/pvectl/internal/resource"
	"github.com/cyokozai/pvectl/internal/runtime"
	"github.com/cyokozai/pvectl/internal/secretref"
	"github.com/cyokozai/pvectl/internal/verbose"
)

// Apply implements resource.Handler: idempotent create-or-update.
//
//	decode → validate → resolve identity (vmid, else name)
//	  not found → sizing required unless cloned → create (direct or clone+reconfigure)
//	  found     → diff managed keys → PUT changed keys / resize grown disks
//	  finally   → converge the power state to spec.runStrategy
func (h *Handler) Apply(ctx context.Context, c api.Client, obj *runtime.Unstructured, opts resource.ApplyOptions) (*resource.ApplyResult, error) {
	name := obj.Metadata.Name
	spec, err := decodeSpec(obj)
	if err != nil {
		return nil, err
	}
	validate := validateSpec
	if opts.DryRun == resource.DryRunClient {
		validate = validateUnknown
	}
	if err := validate(name, spec); err != nil {
		return nil, fmt.Errorf("%s: %w", obj.Source, err)
	}

	warnings, err := resolveSecrets(spec, opts.DryRun)
	if err != nil {
		return nil, fmt.Errorf("%s: virtualmachine %q: %w", obj.Source, name, err)
	}
	keyWarnings, err := resolveSSHKeys(spec, obj.Dir, opts.DryRun)
	if err != nil {
		return nil, fmt.Errorf("%s: virtualmachine %q: %w", obj.Source, name, err)
	}
	warnings = append(warnings, keyWarnings...)

	if opts.DryRun == resource.DryRunClient {
		return &resource.ApplyResult{Action: resource.ActionValidated, Name: name, Warnings: warnings}, nil
	}

	ref, err := h.resolveRef(ctx, c, name, spec)
	if err != nil {
		return nil, err
	}
	if ref == nil {
		if err := validateForCreate(name, spec); err != nil {
			return nil, fmt.Errorf("%s: %w", obj.Source, err)
		}
		return h.applyCreate(ctx, c, name, spec, opts, warnings)
	}
	return h.applyUpdate(ctx, c, name, spec, ref, opts, warnings)
}

// resolveSecrets turns manifest secret references into values. A
// client-side dry-run checks the manifest, not the machine it runs on,
// so an unresolvable reference is reported as a warning there and as an
// error everywhere else.
func resolveSecrets(spec *Spec, dryRun resource.DryRunMode) ([]string, error) {
	ci := spec.CloudInit
	if ci == nil || ci.PasswordFrom == "" {
		return nil, nil
	}
	value, err := secretref.Resolve(ci.PasswordFrom)
	if err == nil {
		ci.resolvedPassword = value
		return nil, nil
	}
	if dryRun == resource.DryRunClient && errors.Is(err, secretref.ErrUnresolved) {
		return []string{fmt.Sprintf("spec.cloudInit.passwordFrom %q is not resolvable here: %v "+
			"(the reference itself is valid; a real apply needs it present)", ci.PasswordFrom, err)}, nil
	}
	return nil, fmt.Errorf("spec.cloudInit.passwordFrom: %w", err)
}

// resolveSSHKeys reads spec.cloudInit.sshKeysFrom into the keys
// typedConfigParams sends and diff compares. dir is the manifest's
// directory. Like resolveSecrets, a client-side dry-run reports an
// unreadable file as a warning (it checks the manifest, not this
// machine); everywhere else it is an error, since a diff or an update
// without the keys would show or write the wrong thing.
func resolveSSHKeys(spec *Spec, dir string, dryRun resource.DryRunMode) ([]string, error) {
	ci := spec.CloudInit
	if ci == nil || ci.SSHKeysFrom == nil {
		return nil, nil
	}
	keys, err := pubkeyfile.Read(ci.SSHKeysFrom.File, dir)
	if err == nil {
		ci.resolvedSSHKeys = keys
		return nil, nil
	}
	if dryRun == resource.DryRunClient && errors.Is(err, pubkeyfile.ErrUnreadable) {
		return []string{fmt.Sprintf("spec.cloudInit.sshKeysFrom.file %q is not readable here: %v "+
			"(the reference itself is valid; a real apply needs it present)", ci.SSHKeysFrom.File, err)}, nil
	}
	return nil, fmt.Errorf("spec.cloudInit.sshKeysFrom.file: %w", err)
}

func (h *Handler) applyCreate(ctx context.Context, c api.Client, name string, spec *Spec, opts resource.ApplyOptions, warnings []string) (*resource.ApplyResult, error) {
	if opts.DryRun == resource.DryRunServer {
		checked, err := h.createDryRun(ctx, c, name, spec)
		if err != nil {
			return nil, err
		}
		return &resource.ApplyResult{Action: resource.ActionCreated, Name: name, Warnings: append(warnings, checked...)}, nil
	}

	vmid := 0
	if spec.VMID != nil {
		vmid = *spec.VMID
	} else {
		next, err := c.NextID(ctx)
		if err != nil {
			return nil, err
		}
		vmid = next
	}

	if spec.Clone != "" {
		if err := h.createFromClone(ctx, c, name, spec, vmid); err != nil {
			return nil, err
		}
	} else {
		if err := c.CreateQemu(ctx, spec.TargetNode, vmid, createParams(name, spec)); err != nil {
			return nil, err
		}
	}

	ref := &api.GuestRef{VMID: vmid, Node: spec.TargetNode, Type: "qemu"}
	if _, err := h.reconcilePower(ctx, c, spec, ref); err != nil {
		return nil, fmt.Errorf("virtualmachine %q was created but could not be brought to runStrategy %s: %w",
			name, spec.RunStrategy, err)
	}
	return &resource.ApplyResult{Action: resource.ActionCreated, Name: name, Warnings: warnings}, nil
}

// createDryRun checks, for --dry-run=server, what a create depends on
// and the cluster can answer without writing: the target node, the
// clone source, and a pinned vmid (#69). A missing node or source fails
// the way the real apply would. A check the API does not answer becomes
// a warning, so that it is not mistaken for a pass. What was checked
// goes to the -v log.
func (h *Handler) createDryRun(ctx context.Context, c api.Client, name string, spec *Spec) ([]string, error) {
	log := verbose.FromContext(ctx)
	var warnings []string

	nodes, err := c.ListNodes(ctx)
	switch {
	case err != nil:
		warnings = append(warnings, fmt.Sprintf("spec.targetNode %q was not checked: the node list could not be read: %v",
			spec.TargetNode, err))
	case len(nodes) == 0:
		// A cluster always has a node; an empty list means this user
		// cannot see them, not that there are none.
		warnings = append(warnings, fmt.Sprintf("spec.targetNode %q was not checked: the node list came back empty",
			spec.TargetNode))
	default:
		node := findNode(nodes, spec.TargetNode)
		if node == nil {
			return nil, fmt.Errorf("virtualmachine %q: spec.targetNode %q is not a node of this cluster (nodes: %s)",
				name, spec.TargetNode, nodeNames(nodes))
		}
		if node.Status != "" && node.Status != "online" {
			warnings = append(warnings, fmt.Sprintf("node %q is %s; the create would fail unless it is online",
				node.Name, node.Status))
		}
		log.Logf(verbose.LevelPlan, "server dry-run: node %q exists (status %s)", node.Name, node.Status)
	}

	if spec.Clone != "" {
		src, err := resource.FindManifestGuest(ctx, c, resource.VirtualMachine, spec.Clone)
		if err != nil {
			return nil, fmt.Errorf("clone source %q: %w", spec.Clone, err)
		}
		log.Logf(verbose.LevelPlan, "server dry-run: clone source %q is vmid %d on node %s", spec.Clone, src.VMID, src.Node)
	}

	if spec.VMID != nil {
		// resolveRef already looked the vmid up and found no guest.
		log.Logf(verbose.LevelPlan, "server dry-run: vmid %d is not used by any guest", *spec.VMID)
	}
	return warnings, nil
}

func findNode(nodes []api.NodeSummary, name string) *api.NodeSummary {
	for i := range nodes {
		if nodes[i].Name == name {
			return &nodes[i]
		}
	}
	return nil
}

func nodeNames(nodes []api.NodeSummary) string {
	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.Name
	}
	return strings.Join(names, ", ")
}

// createFromClone clones the source and then applies the manifest's
// config on top — resources, networks, cloud-init, tags, and onboot are
// honored instead of silently inheriting the source's values.
func (h *Handler) createFromClone(ctx context.Context, c api.Client, name string, spec *Spec, vmid int) error {
	// Only a VM can be a clone source; a container sharing the name is
	// skipped rather than reported as ambiguous (ADR-010 §1).
	src, err := resource.FindManifestGuest(ctx, c, resource.VirtualMachine, spec.Clone)
	if err != nil {
		return fmt.Errorf("clone source %q: %w", spec.Clone, err)
	}

	if err := c.CloneQemu(ctx, summaryRef(src), cloneParams(name, spec, vmid)); err != nil {
		return err
	}

	post := configParams(name, spec)
	if len(post) == 0 {
		return nil
	}
	newRef := &api.GuestRef{VMID: vmid, Node: spec.TargetNode, Type: "qemu"}
	if err := c.UpdateQemuConfig(ctx, newRef, post); err != nil {
		return fmt.Errorf("clone of %q succeeded but post-clone configuration failed: %w", spec.Clone, err)
	}
	return nil
}

func (h *Handler) applyUpdate(ctx context.Context, c api.Client, name string, spec *Spec, ref *api.GuestRef, opts resource.ApplyOptions, warnings []string) (*resource.ApplyResult, error) {
	if ref.Node != spec.TargetNode {
		return nil, fmt.Errorf("virtualmachine %q exists on node %q but the manifest declares %q; apply does not migrate (use the Proxmox migrate API)",
			name, ref.Node, spec.TargetNode)
	}

	// The cluster row carries the pool, which GuestRef does not know.
	// Fetched only when the manifest declares one. The power state is
	// not taken from it: see plannedPower.
	var summary *api.GuestSummary
	if spec.Pool != "" {
		var err error
		summary, err = h.summaryByID(ctx, c, ref.VMID)
		switch {
		case errors.Is(err, api.ErrNotFound):
			// No row yet for a VM created a moment ago (#129).
			warnings = append(warnings, fmt.Sprintf("spec.pool %q was not checked: the cluster does not list vmid %d yet",
				spec.Pool, ref.VMID))
		case err != nil:
			return nil, err
		}
	}
	if err := checkCreateOnly(name, spec, summary); err != nil {
		return nil, err
	}

	desired := desiredParams(name, spec)
	current, err := c.QemuConfig(ctx, ref)
	if err != nil {
		return nil, err
	}
	d := diff.Compute(current, desired, NormalizeRules(desired))

	// The power state is part of the desired state, so an otherwise
	// identical config still counts as a change when runStrategy asks
	// for a transition.
	power, err := h.plannedPower(ctx, c, spec, ref)
	if err != nil {
		return nil, err
	}
	if d.Empty() && power == powerNone {
		return &resource.ApplyResult{Action: resource.ActionUnchanged, Name: name, Warnings: warnings}, nil
	}

	put, resizes, err := h.planUpdate(name, current, desired, d)
	if err != nil {
		return nil, err
	}

	if opts.DryRun == resource.DryRunServer {
		return &resource.ApplyResult{Action: resource.ActionConfigured, Name: name, Diff: &d, Warnings: warnings}, nil
	}

	if len(put) > 0 {
		if err := c.UpdateQemuConfig(ctx, ref, put); err != nil {
			return nil, err
		}
	}
	for _, r := range resizes {
		path := fmt.Sprintf("/nodes/%s/qemu/%d/resize", ref.Node, ref.VMID)
		if err := c.Raw().PutTask(ctx, path, map[string]any{"disk": r.disk, "size": r.size}); err != nil {
			return nil, fmt.Errorf("failed to resize disk %s: %w", r.disk, err)
		}
	}
	if err := h.applyPower(ctx, c, power, ref); err != nil {
		return nil, fmt.Errorf("virtualmachine %q was configured but could not be brought to runStrategy %s: %w",
			name, spec.RunStrategy, err)
	}
	return &resource.ApplyResult{Action: resource.ActionConfigured, Name: name, Diff: &d, Warnings: warnings}, nil
}

// powerAction is the transition runStrategy asks for, if any.
type powerAction string

const (
	powerNone  powerAction = ""
	powerStart powerAction = "start"
	powerStop  powerAction = "stop"
)

// wantsPowerConvergence reports whether a strategy has an opinion about
// the power state. Manual (the default) does not, and so costs no API
// call either.
func wantsPowerConvergence(s RunStrategy) bool {
	return s == RunStrategyAlways || s == RunStrategyHalted
}

// plannedPowerFor reports the transition runStrategy wants given the
// live power state (status/current's "status").
func plannedPowerFor(s RunStrategy, status string) powerAction {
	if !wantsPowerConvergence(s) {
		return powerNone
	}
	running := status == "running"
	switch {
	case s == RunStrategyAlways && !running:
		return powerStart
	case s == RunStrategyHalted && running:
		return powerStop
	default:
		return powerNone
	}
}

// plannedPower reads the live power state and reports the transition
// spec.runStrategy wants. The state comes from status/current, not the
// cluster row: /cluster/resources is refreshed by pvestatd only every
// few seconds, so right after a start or stop it still reports the old
// state and apply would answer "unchanged" (#109). Manual and an
// undeclared runStrategy read nothing.
func (h *Handler) plannedPower(ctx context.Context, c api.Client, spec *Spec, ref *api.GuestRef) (powerAction, error) {
	if !wantsPowerConvergence(spec.RunStrategy) {
		return powerNone, nil
	}
	status, err := c.GuestStatus(ctx, ref)
	if err != nil {
		return powerNone, err
	}
	return plannedPowerFor(spec.RunStrategy, status), nil
}

// checkCreateOnly rejects create-only fields whose declared value does
// not match the live one. Silently ignoring them is the most confusing
// failure there is: the manifest says one thing and the cluster keeps
// doing another (ADR-006 §6).
//
// spec.clone and spec.fullClone are exempt because Proxmox records no
// provenance — there is no live value to disagree with, and a manifest
// for a VM that was cloned keeps declaring where it came from. They are
// read as statements of origin, not as instructions.
func checkCreateOnly(name string, spec *Spec, summary *api.GuestSummary) error {
	if spec.Pool == "" || summary == nil || spec.Pool == summary.Pool {
		return nil
	}
	live := summary.Pool
	if live == "" {
		live = "(none)"
	}
	return fmt.Errorf("virtualmachine %q: spec.pool is create-only; the manifest declares %q but the VM is in pool %s — "+
		"move it with the Proxmox pool API, or drop spec.pool from the manifest", name, spec.Pool, live)
}

// applyPower performs the planned transition.
func (h *Handler) applyPower(ctx context.Context, c api.Client, action powerAction, ref *api.GuestRef) error {
	switch action {
	case powerStart:
		return c.StartGuest(ctx, ref)
	case powerStop:
		return c.StopGuest(ctx, ref)
	default:
		return nil
	}
}

// reconcilePower plans and performs in one step. Reports whether the
// power state was changed.
func (h *Handler) reconcilePower(ctx context.Context, c api.Client, spec *Spec, ref *api.GuestRef) (bool, error) {
	action, err := h.plannedPower(ctx, c, spec, ref)
	if err != nil || action == powerNone {
		return false, err
	}
	return true, h.applyPower(ctx, c, action, ref)
}

// summaryByID returns the cluster-level row for a vmid: the pool, which
// GuestRef alone does not carry.
func (h *Handler) summaryByID(ctx context.Context, c api.Client, vmid int) (*api.GuestSummary, error) {
	guests, err := c.ListGuests(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range guests {
		if g.VMID == vmid {
			return &g, nil
		}
	}
	return nil, fmt.Errorf("vmid %d: %w", vmid, api.ErrNotFound)
}

type resizeOp struct {
	disk string
	size string
}

// planUpdate turns diff entries into a config PUT payload plus resize
// operations, rejecting changes Proxmox cannot perform in place.
func (h *Handler) planUpdate(name string, current, desired map[string]any, d diff.Result) (map[string]any, []resizeOp, error) {
	put := map[string]any{}
	var resizes []resizeOp

	for _, e := range d.Entries {
		curRaw, exists := current[e.Key]
		if rxNetKey.MatchString(e.Key) {
			// A new slot merges onto nothing, which still strips the
			// empty sub-keys that stand for `tag: 0`.
			curStr := ""
			if exists {
				curStr = fmt.Sprintf("%v", curRaw)
			}
			put[e.Key] = mergeNetValue(curStr, fmt.Sprintf("%v", desired[e.Key]))
			continue
		}
		if !rxDiskKey.MatchString(e.Key) {
			put[e.Key] = desired[e.Key]
			continue
		}

		if !exists {
			// New disk slot: allocation syntax works on config PUT.
			put[e.Key] = desired[e.Key]
			continue
		}
		cur := parseDiskValue(fmt.Sprintf("%v", curRaw))
		des := parseDiskValue(fmt.Sprintf("%v", desired[e.Key]))

		if des.Storage != cur.Storage {
			return nil, nil, fmt.Errorf("virtualmachine %q: cannot change storage of %s from %q to %q in place; move the disk manually",
				name, e.Key, cur.Storage, des.Storage)
		}
		if desFormat, ok := des.Opts["format"]; ok {
			if curFormat, ok := cur.Opts["format"]; ok && curFormat != desFormat {
				return nil, nil, fmt.Errorf("virtualmachine %q: cannot change format of %s from %q to %q; recreate the disk manually",
					name, e.Key, curFormat, desFormat)
			}
		}
		switch {
		case des.SizeBytes < cur.SizeBytes:
			return nil, nil, fmt.Errorf("virtualmachine %q: cannot shrink %s from %s to %s (Proxmox VE does not support shrinking)",
				name, e.Key, bytesToSizeString(cur.SizeBytes), bytesToSizeString(des.SizeBytes))
		case des.SizeBytes > cur.SizeBytes:
			resizes = append(resizes, resizeOp{disk: e.Key, size: bytesToSizeString(des.SizeBytes)})
		}

		if value, changed := rebuildDiskValue(cur, des); changed {
			put[e.Key] = value
		}
	}
	return put, resizes, nil
}

// mergeNetValue lays the written NIC sub-keys over the live ones. A
// config PUT replaces the whole netN value, so anything the manifest
// does not write — the MAC first of all, then firewall, queues, mtu,
// link_down, rate, ... — is carried over from live; otherwise Proxmox
// would hand out a new MAC (ADR-005). A MAC the manifest does pin wins.
// A sub-key written with an empty value is declared absent (`tag: 0`)
// and is removed instead of carried over.
func mergeNetValue(curStr, desStr string) string {
	cur, des := parseNetValue(curStr), parseNetValue(desStr)
	merged := cur.Opts
	for k, v := range des.Opts {
		if v == "" {
			delete(merged, k)
			continue
		}
		merged[k] = v
	}
	mac := cur.MAC
	if des.MAC != "" {
		mac = des.MAC
	}
	head := des.Model
	if mac != "" {
		head += "=" + mac
	}
	return head + optsSuffix(merged)
}

// rebuildDiskValue merges the manifest's disk options onto the existing
// volume value ("storage:volume,opts"). Reports changed=false when the
// options already match (size-only growth goes through resize instead).
func rebuildDiskValue(cur diskValue, des diskValue) (string, bool) {
	changed := false
	merged := map[string]string{}
	for k, v := range cur.Opts {
		merged[k] = v
	}
	for k, v := range des.Opts {
		if merged[k] != v {
			merged[k] = v
			changed = true
		}
	}
	if !changed {
		return "", false
	}
	if cur.SizeRaw != "" {
		merged["size"] = cur.SizeRaw
	}
	return cur.Storage + ":" + cur.Volume + optsSuffix(merged), true
}

// Diff implements resource.Handler for the diff command: live state vs
// manifest, without writing anything.
func (h *Handler) Diff(ctx context.Context, c api.Client, obj *runtime.Unstructured) (*diff.Result, error) {
	name := obj.Metadata.Name
	spec, err := decodeSpec(obj)
	if err != nil {
		return nil, err
	}
	if err := validateSpec(name, spec); err != nil {
		return nil, fmt.Errorf("%s: %w", obj.Source, err)
	}
	if _, err := resolveSSHKeys(spec, obj.Dir, resource.DryRunNone); err != nil {
		return nil, fmt.Errorf("%s: virtualmachine %q: %w", obj.Source, name, err)
	}

	desired := desiredParams(name, spec)

	ref, err := h.resolveRef(ctx, c, name, spec)
	if err != nil && !errors.Is(err, api.ErrNotFound) {
		return nil, err
	}
	current := map[string]any{}
	if ref == nil {
		if err := validateForCreate(name, spec); err != nil {
			return nil, fmt.Errorf("%s: %w", obj.Source, err)
		}
	} else {
		current, err = c.QemuConfig(ctx, ref)
		if err != nil {
			return nil, err
		}
	}
	d := diff.Compute(current, desired, NormalizeRules(desired))
	return &d, nil
}
