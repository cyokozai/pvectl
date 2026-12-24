package vm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/printer"
	"github.com/cyokozai/pvectl/internal/resource"
	"github.com/cyokozai/pvectl/internal/resource/guestnet"
	"github.com/cyokozai/pvectl/internal/runtime"
	"github.com/cyokozai/pvectl/internal/verbose"
)

// Handler implements resource.Handler for VirtualMachine.
type Handler struct{}

// Interface guards.
var (
	_ resource.Handler = (*Handler)(nil)
	_ resource.Applier = (*Handler)(nil)
	_ resource.Deleter = (*Handler)(nil)
	_ resource.Starter = (*Handler)(nil)
	_ resource.Stopper = (*Handler)(nil)
)

// NewHandler returns the VirtualMachine handler.
func NewHandler() *Handler { return &Handler{} }

// GVK implements resource.Handler.
func (h *Handler) GVK() runtime.GVK { return GroupVersionKind }

// Aliases implements resource.Handler.
func (h *Handler) Aliases() []string {
	return []string{"vm", "vms", "virtualmachine", "virtualmachines"}
}

// Columns implements resource.Handler. The default columns read the
// cluster list only. The wide ones add what the hypervisor observes
// (usage from the same list, NICs from the config) and the addresses
// the guest agent reports, which get reads only for -o wide (#97).
// A VM with several NICs shows each NIC column as a comma list in netN
// order; status in -o yaml carries the same values unabridged.
func (h *Handler) Columns(bool) []printer.Column {
	vm := func(o printer.Object) *VM { return o.(*VM) }
	running := func(o printer.Object) bool { return vm(o).Status.State == "running" }
	usage := func(f func(*Status) uint64) func(printer.Object) string {
		return func(o printer.Object) string {
			if !running(o) {
				return "-"
			}
			return guestnet.Bytes(f(vm(o).Status))
		}
	}
	return []printer.Column{
		{Name: "NAME", Extract: func(o printer.Object) string { return vm(o).Metadata.Name }},
		{Name: "VMID", Extract: func(o printer.Object) string { return fmt.Sprintf("%d", vm(o).Status.VMID) }},
		{Name: "NODE", Extract: func(o printer.Object) string { return vm(o).Status.Node }},
		{Name: "STATUS", Extract: func(o printer.Object) string { return vm(o).Status.State }},
		{Name: "vCPUS", Extract: func(o printer.Object) string { return fmt.Sprintf("%d", vm(o).Status.VCPUs) }},
		{Name: "MEMORY", Extract: func(o printer.Object) string { return fmt.Sprintf("%dMi", vm(o).Status.MaxMem>>20) }},
		{Name: "UPTIME", WideOnly: true, Extract: func(o printer.Object) string { return formatUptime(vm(o).Status.Uptime) }},
		{Name: "CPU%", WideOnly: true, Extract: func(o printer.Object) string {
			if !running(o) {
				return "-"
			}
			return fmt.Sprintf("%.0f%%", vm(o).Status.CPU*100)
		}},
		{Name: "MEM-USED", WideOnly: true, Extract: usage(func(s *Status) uint64 { return s.MemoryUsed })},
		{Name: "DISK", WideOnly: true, Extract: func(o printer.Object) string { return diskCell(vm(o).Status) }},
		{Name: "NETIN", WideOnly: true, Extract: usage(func(s *Status) uint64 { return s.NetIn })},
		{Name: "NETOUT", WideOnly: true, Extract: usage(func(s *Status) uint64 { return s.NetOut })},
		{Name: "HA", WideOnly: true, Extract: func(o printer.Object) string { return guestnet.OrDash(vm(o).Status.HA) }},
		{Name: "LOCK", WideOnly: true, Extract: func(o printer.Object) string { return guestnet.OrDash(vm(o).Status.Lock) }},
		{Name: "POOL", WideOnly: true, Extract: func(o printer.Object) string { return guestnet.OrDash(vm(o).Status.Pool) }},
		{Name: "TEMPLATE", WideOnly: true, Extract: func(o printer.Object) string {
			if vm(o).Status.Template {
				return "true"
			}
			return "-"
		}},
		{Name: "IP", WideOnly: true, Extract: func(o printer.Object) string { return vm(o).ipCell() }},
		{Name: "MODEL", WideOnly: true, Extract: vmNICs(func(n NetworkStatus) string { return n.Model })},
		{Name: "MAC", WideOnly: true, Extract: vmNICs(func(n NetworkStatus) string { return n.MACAddress })},
		{Name: "BRIDGE", WideOnly: true, Extract: vmNICs(func(n NetworkStatus) string { return n.Bridge })},
		{Name: "VLAN", WideOnly: true, Extract: vmNICs(func(n NetworkStatus) string {
			if n.VLAN <= 0 {
				return ""
			}
			return fmt.Sprintf("%d", n.VLAN)
		})},
		{Name: "FW", WideOnly: true, Extract: vmNICs(func(n NetworkStatus) string { return onOff(n.Firewall) })},
		{Name: "TAGS", WideOnly: true, Extract: func(o printer.Object) string { return strings.Join(vm(o).Spec.Tags, ",") }},
	}
}

// vmNICs renders one NIC property per NIC, joined in netN order. A
// failed config read shows its reason instead.
func vmNICs(field func(NetworkStatus) string) func(printer.Object) string {
	return func(o printer.Object) string {
		v := o.(*VM)
		if v.configErr != nil {
			return guestnet.Reason(v.configErr)
		}
		values := make([]string, len(v.Status.Networks))
		for i, n := range v.Status.Networks {
			values[i] = field(n)
		}
		return guestnet.Join(values)
	}
}

// ipCell is the IP column: addresses, or why there are none.
func (vm *VM) ipCell() string {
	switch {
	case vm.configErr != nil:
		return guestnet.Reason(vm.configErr)
	case vm.network == nil:
		return "-"
	}
	return guestnet.Cell(vm.Status.IPAddresses, vm.Status.IPAddressesFrom == guestnet.FromConfig, vm.network.err)
}

// diskCell shows the disk size, and the used part when the node knows
// it (for VMs it usually does not: the cluster list reports 0).
func diskCell(s *Status) string {
	if s.Disk > 0 {
		return guestnet.Bytes(s.Disk) + "/" + guestnet.Bytes(s.MaxDisk)
	}
	if s.MaxDisk == 0 {
		return "-"
	}
	return guestnet.Bytes(s.MaxDisk)
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// List implements resource.Handler. Without opts.Detail it builds
// objects from the cluster resource list alone: one API call, no
// per-VM reads. With it, each VM's config and network are read too, in
// parallel (#96), and the rows keep VMID order.
func (h *Handler) List(ctx context.Context, c api.Client, opts resource.ReadOptions) ([]printer.Object, error) {
	guests, err := c.ListGuests(ctx)
	if err != nil {
		return nil, err
	}
	var summaries []api.GuestSummary
	for _, g := range guests {
		if g.Type == "qemu" {
			summaries = append(summaries, g)
		}
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].VMID < summaries[j].VMID })

	vms := make([]*VM, len(summaries))
	if opts.Detail {
		resource.ForEach(ctx, len(summaries), opts.Concurrency, func(ctx context.Context, i int) {
			vms[i] = readDetail(ctx, c, summaries[i])
		})
		if opts.RequireConfig {
			var errs []error
			for _, obj := range vms {
				if obj.configErr != nil {
					errs = append(errs, fmt.Errorf("virtualmachine %q (vmid %d): config not read, so its spec cannot be printed: %w",
						obj.Metadata.Name, obj.Status.VMID, obj.configErr))
				}
			}
			if err := errors.Join(errs...); err != nil {
				return nil, err
			}
		}
	} else {
		for i, g := range summaries {
			vms[i] = newVMFromSummary(g)
		}
	}

	objs := make([]printer.Object, len(vms))
	for i, vm := range vms {
		objs[i] = vm
	}
	return objs, nil
}

// Get implements resource.Handler. The returned object round-trips:
// `get vm x -o yaml | pvectl apply -f -` applies as unchanged. With
// opts.Detail the VM's network is read as well.
func (h *Handler) Get(ctx context.Context, c api.Client, name string, opts resource.ReadOptions) (printer.Object, error) {
	summary, err := h.findQemu(ctx, c, name)
	if err != nil {
		return nil, err
	}
	cfg, err := c.QemuConfig(ctx, summaryRef(summary))
	if err != nil {
		return nil, err
	}
	vm := newVMFromConfig(*summary, cfg)
	if opts.Detail {
		vm.readNetwork(ctx, c, *summary, cfg)
	}
	return vm, nil
}

// Delete implements resource.Handler.
func (h *Handler) Delete(ctx context.Context, c api.Client, name string) error {
	summary, err := h.findQemu(ctx, c, name)
	if err != nil {
		return err
	}
	ref := summaryRef(summary)
	// PVE refuses to destroy a running VM with a bare 500; say how to
	// get past it instead (#112). status/current, not the cluster row,
	// which lags behind a recent start or stop (#109).
	status, err := c.GuestStatus(ctx, ref)
	if err != nil {
		return err
	}
	if status == "running" {
		return fmt.Errorf("virtualmachine %q is running — stop it first (pvectl stop vm %s)", name, name)
	}
	return c.DeleteGuest(ctx, ref)
}

// Start implements resource.Starter.
func (h *Handler) Start(ctx context.Context, c api.Client, name string) error {
	summary, err := h.findQemu(ctx, c, name)
	if err != nil {
		return err
	}
	return c.StartGuest(ctx, summaryRef(summary))
}

// Stop implements resource.Stopper.
func (h *Handler) Stop(ctx context.Context, c api.Client, name string) error {
	summary, err := h.findQemu(ctx, c, name)
	if err != nil {
		return err
	}
	return c.StopGuest(ctx, summaryRef(summary))
}

// Describe implements resource.Handler.
func (h *Handler) Describe(ctx context.Context, c api.Client, name string, w io.Writer) error {
	obj, err := h.Get(ctx, c, name, resource.ReadOptions{Detail: true})
	if err != nil {
		return err
	}
	vm := obj.(*VM)

	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	p := func(format string, args ...any) { fmt.Fprintf(tw, format+"\n", args...) } //nolint:errcheck // buffered writer, flushed below

	p("Name:\t%s", vm.Metadata.Name)
	p("Kind:\t%s", vm.Kind)
	p("VMID:\t%d", vm.Status.VMID)
	p("Node:\t%s", vm.Status.Node)
	p("Status:\t%s", vm.Status.State)
	if vm.Status.Uptime > 0 {
		p("Uptime:\t%s", formatUptime(vm.Status.Uptime))
	}
	cpu := vm.Spec.Resources.CPU
	cpuLine := fmt.Sprintf("%d cores", cpu.Cores)
	if cpu.Sockets > 0 {
		cpuLine += fmt.Sprintf(", %d sockets", cpu.Sockets)
	}
	if cpu.Type != "" {
		cpuLine += fmt.Sprintf(" (%s)", cpu.Type)
	}
	p("CPU:\t%s", cpuLine)
	p("Memory:\t%d MB", vm.Spec.Resources.Memory)
	describeUsage(p, vm.Status)
	if vm.Spec.Description != "" {
		p("Description:\t%s", vm.Spec.Description)
	}
	if len(vm.Spec.Disks) > 0 {
		p("Disks:\t")
		for _, d := range vm.Spec.Disks {
			line := fmt.Sprintf("  %s:\t%s %s", d.Name, d.Storage, d.Size)
			if d.Cache != "" {
				line += " cache=" + d.Cache
			}
			if d.Format != "" {
				line += " format=" + d.Format
			}
			p("%s", line)
		}
	}
	describeNetworks(p, vm)
	if ci := vm.Spec.CloudInit; ci != nil {
		p("CloudInit:\t")
		if ci.User != "" {
			p("  User:\t%s", ci.User)
		}
		if len(ci.SSHKeys) > 0 {
			p("  SSHKeys:\t%d key(s)", len(ci.SSHKeys))
		}
		if ci.IPConfig != "" {
			p("  IPConfig:\t%s", ci.IPConfig)
		}
		if ci.Nameserver != "" {
			p("  Nameserver:\t%s", ci.Nameserver)
		}
	}
	if vm.Spec.StartOnBoot != nil {
		p("StartOnBoot:\t%t", *vm.Spec.StartOnBoot)
	}
	if len(vm.Spec.Tags) > 0 {
		p("Tags:\t%s", strings.Join(vm.Spec.Tags, ", "))
	}
	return tw.Flush()
}

// findQemu resolves a qemu guest by name, returning its cluster summary.
func (h *Handler) findQemu(ctx context.Context, c api.Client, name string) (*api.GuestSummary, error) {
	guests, err := c.ListGuests(ctx)
	if err != nil {
		return nil, err
	}
	var matches, qemuMatches []api.GuestSummary
	for _, g := range guests {
		if g.Name != name {
			continue
		}
		matches = append(matches, g)
		if g.Type == "qemu" {
			qemuMatches = append(qemuMatches, g)
		}
	}
	if len(qemuMatches) == 0 {
		if qemuMatches, err = namelessByConfig(ctx, c, guests, name); err != nil {
			return nil, err
		}
	}
	if len(qemuMatches) == 0 {
		// Created a moment ago: no row at all yet (#119).
		if qemuMatches, err = api.NamedOnNodes(ctx, c, "qemu", name); err != nil {
			return nil, err
		}
	}
	log := verbose.FromContext(ctx)
	switch {
	case len(qemuMatches) == 1:
		log.Logf(verbose.LevelResolve, "resolved virtualmachine %q to vmid %d on node %s",
			name, qemuMatches[0].VMID, qemuMatches[0].Node)
		return &qemuMatches[0], nil
	case len(qemuMatches) > 1:
		ids := make([]string, len(qemuMatches))
		for i, m := range qemuMatches {
			ids[i] = fmt.Sprintf("%d (node %s)", m.VMID, m.Node)
		}
		return nil, fmt.Errorf("virtualmachine %q matches vmids %s; identify it by spec.vmid: %w",
			name, strings.Join(ids, ", "), api.ErrAmbiguousName)
	case len(matches) > 0:
		// Names are resolved per kind (ADR-010 §1): a container that
		// shares the name is a different object, so this VM does not
		// exist. The hint keeps "get vm <lxc name>" from looking like a
		// silent miss.
		log.Logf(verbose.LevelResolve, "no virtualmachine named %q; a %s guest (vmid %d) has that name",
			name, matches[0].Type, matches[0].VMID)
		return nil, fmt.Errorf("virtualmachine %q: %w (a %s guest has that name, and it is not a VirtualMachine)",
			name, api.ErrNotFound, matches[0].Type)
	default:
		log.Logf(verbose.LevelResolve, "no virtualmachine named %q among %d cluster guests", name, len(guests))
		return nil, fmt.Errorf("virtualmachine %q: %w", name, api.ErrNotFound)
	}
}

// resolveRef finds the guest a manifest refers to: by vmid when pinned,
// else by name among qemu guests only. Returns nil when the VM does not
// exist yet. An LXC container with the same name is a different object
// (ADR-010 §1) and neither matches nor blocks the VM.
func (h *Handler) resolveRef(ctx context.Context, c api.Client, name string, spec *Spec) (*api.GuestRef, error) {
	if spec.VMID != nil {
		// The cluster row, not GuestByID, because the owner's name is
		// needed: an update sends name, so a vmid owned by a differently
		// named guest would rename that guest (#82).
		owner, err := h.summaryByID(ctx, c, *spec.VMID)
		if err == nil {
			// A config read failure is returned as it is: ErrNotFound
			// here must not fall through to the create branch below.
			if owner, err = nameFromConfig(ctx, c, owner, name); err != nil {
				return nil, err
			}
		}
		switch {
		case err == nil:
			if err := checkVMIDOwner(name, *spec.VMID, owner); err != nil {
				return nil, err
			}
			return summaryRef(owner), nil
		case errors.Is(err, api.ErrNotFound):
			// Creating under a pinned vmid: the name must not already be
			// taken by another VM, or apply would duplicate it.
			existing, findErr := h.findQemu(ctx, c, name)
			if findErr == nil {
				// The VM found by name can be the pinned one itself:
				// created a moment ago, it is on its node's list but not
				// yet in the cluster list read above (#129).
				if existing.VMID == *spec.VMID {
					return summaryRef(existing), nil
				}
				return nil, fmt.Errorf("virtualmachine %q already exists as vmid %d, but the manifest declares vmid %d",
					name, existing.VMID, *spec.VMID)
			}
			if !errors.Is(findErr, api.ErrNotFound) {
				return nil, findErr
			}
			return nil, nil
		default:
			return nil, err
		}
	}

	summary, err := h.findQemu(ctx, c, name)
	switch {
	case err == nil:
		return summaryRef(summary), nil
	case errors.Is(err, api.ErrNotFound):
		return nil, nil
	default:
		return nil, err
	}
}

// summaryRef turns a cluster row into the reference API calls take.
func summaryRef(g *api.GuestSummary) *api.GuestRef {
	return &api.GuestRef{VMID: g.VMID, Node: g.Node, Type: g.Type}
}

// formatUptime renders seconds as "3d4h", "2h5m", or "42s".
func formatUptime(seconds int64) string {
	if seconds <= 0 {
		return "-"
	}
	d := seconds / 86400
	hr := (seconds % 86400) / 3600
	m := (seconds % 3600) / 60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd%dh", d, hr)
	case hr > 0:
		return fmt.Sprintf("%dh%dm", hr, m)
	case m > 0:
		return fmt.Sprintf("%dm%ds", m, seconds%60)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

// describeUsage prints what the node observes about the VM.
func describeUsage(p func(string, ...any), st *Status) {
	if st.State == "running" {
		p("CPU Usage:\t%.0f%% of %d vCPUs", st.CPU*100, st.VCPUs)
		p("Memory Used:\t%s of %s", guestnet.Bytes(st.MemoryUsed), guestnet.Bytes(st.MaxMem))
		p("Network I/O:\tin %s, out %s", guestnet.Bytes(st.NetIn), guestnet.Bytes(st.NetOut))
		p("Disk I/O:\tread %s, write %s", guestnet.Bytes(st.DiskRead), guestnet.Bytes(st.DiskWrite))
	}
	if st.MaxDisk > 0 {
		p("Disk:\t%s", diskCell(st))
	}
	if st.HA != "" {
		p("HA:\t%s", st.HA)
	}
	if st.Lock != "" {
		p("Lock:\t%s", st.Lock)
	}
	if st.Pool != "" {
		p("Pool:\t%s", st.Pool)
	}
	if st.Template {
		p("Template:\ttrue")
	}
}

// describeNetworks prints every NIC with all it carries, then the
// addresses, or the full reason there are none.
func describeNetworks(p func(string, ...any), vm *VM) {
	st := vm.Status
	if len(st.Networks) > 0 {
		p("Networks:\t")
		for _, n := range st.Networks {
			line := fmt.Sprintf("  %s:\t%s", n.Name, n.Model)
			if n.MACAddress != "" {
				line += " mac=" + n.MACAddress
			}
			line += " bridge=" + n.Bridge
			if n.VLAN > 0 {
				line += fmt.Sprintf(" vlan=%d", n.VLAN)
			}
			if n.Trunks != "" {
				line += " trunks=" + n.Trunks
			}
			line += " firewall=" + onOff(n.Firewall)
			if n.Rate != "" {
				line += " rate=" + n.Rate + "MB/s"
			}
			if n.MTU > 0 {
				line += fmt.Sprintf(" mtu=%d", n.MTU)
			}
			if n.Queues > 0 {
				line += fmt.Sprintf(" queues=%d", n.Queues)
			}
			if n.LinkDown {
				line += " link=down"
			}
			p("%s", line)
		}
	}
	if st.ConfigError != "" {
		p("Config:\tnot read: %s", st.ConfigError)
	}
	if vm.network == nil {
		return
	}
	switch {
	case len(st.IPAddresses) > 0 && st.IPAddressesFrom == guestnet.FromConfig:
		p("IP Addresses:\t%s (from the config: the guest agent gave none)", strings.Join(st.IPAddresses, ", "))
	case len(st.IPAddresses) > 0:
		p("IP Addresses:\t%s", strings.Join(st.IPAddresses, ", "))
	default:
		p("IP Addresses:\t%s", guestnet.Cell(nil, false, vm.network.err))
	}
	if st.IPAddressesError != "" {
		p("  Reason:\t%s", st.IPAddressesError)
	}
	if len(st.Interfaces) > 0 {
		p("Guest Interfaces:\t")
		for _, ifc := range st.Interfaces {
			p("  %s:\t%s %s", ifc.Name, ifc.MACAddress, strings.Join(ifc.IPAddresses, " "))
		}
	}
}

// nameFromConfig names a VM by the name in its config when the cluster
// row does not carry want. pvestatd refreshes /cluster/resources only
// every few seconds, so a VM created moments ago is listed without a
// name (#111) or under Proxmox's placeholder "VM <vmid>" (#127); its
// config is not behind. A row named want, and a guest of another kind,
// are returned as they are, without the extra GET, and so is the row of
// a config that has no name.
func nameFromConfig(ctx context.Context, c api.Client, owner *api.GuestSummary, want string) (*api.GuestSummary, error) {
	if owner.Name == want || owner.Type != "qemu" {
		return owner, nil
	}
	cfg, err := c.QemuConfig(ctx, summaryRef(owner))
	if err != nil {
		return nil, err
	}
	configName, _ := cfg["name"].(string)
	if configName == "" {
		return owner, nil
	}
	named := *owner
	named.Name = configName
	return &named, nil
}

// namelessByConfig returns the qemu guests whose cluster row has no
// name yet but whose config names them name. A VM created moments ago
// is listed without a name until pvestatd catches up (#116), so a
// lookup by name that matched no row asks the nameless rows' configs.
// A row whose guest is gone by the time its config is read is skipped.
func namelessByConfig(ctx context.Context, c api.Client, guests []api.GuestSummary, name string) ([]api.GuestSummary, error) {
	var matches []api.GuestSummary
	for i := range guests {
		if guests[i].Name != "" || guests[i].Type != "qemu" {
			continue
		}
		named, err := nameFromConfig(ctx, c, &guests[i], name)
		switch {
		case errors.Is(err, api.ErrNotFound):
			continue
		case err != nil:
			return nil, err
		}
		if named.Name == name {
			matches = append(matches, *named)
		}
	}
	return matches, nil
}

// checkVMIDOwner rejects a pinned vmid that belongs to a different
// object than the manifest names: a guest of another kind, or a VM
// with another name. Treating it as an update would rewrite that
// guest — its name first of all — under the manifest's name (#82).
func checkVMIDOwner(name string, vmid int, owner *api.GuestSummary) error {
	if owner.Type != "qemu" {
		return fmt.Errorf("virtualmachine %q: spec.vmid %d belongs to %s guest %q, not a VirtualMachine — "+
			"drop spec.vmid to resolve the VM by metadata.name (it is created only if no VM has that name), or pin the vmid of the VM you mean", name, vmid, owner.Type, owner.Name)
	}
	if owner.Name != name {
		return fmt.Errorf("virtualmachine %q: spec.vmid %d belongs to virtualmachine %q — "+
			"drop spec.vmid to resolve the VM by metadata.name (it is created only if no VM has that name), or set metadata.name to %q to manage that VM", name, vmid, owner.Name, owner.Name)
	}
	return nil
}
