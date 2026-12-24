package lxc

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

// Handler implements resource.Handler for LinuxContainer.
type Handler struct{}

// Interface guards: every verb ADR-010 §6 lists. exec is not among
// them (there is no REST exec for containers), and migrate is wired in
// the command layer.
var (
	_ resource.Handler = (*Handler)(nil)
	_ resource.Applier = (*Handler)(nil)
	_ resource.Deleter = (*Handler)(nil)
	_ resource.Starter = (*Handler)(nil)
	_ resource.Stopper = (*Handler)(nil)
)

// NewHandler returns the LinuxContainer handler.
func NewHandler() *Handler { return &Handler{} }

// GVK implements resource.Handler.
func (h *Handler) GVK() runtime.GVK { return GroupVersionKind }

// Aliases implements resource.Handler.
func (h *Handler) Aliases() []string {
	return []string{"lxc", "ct", "linuxcontainer", "linuxcontainers"}
}

// Columns implements resource.Handler. The default columns read the
// cluster list only; the wide ones add the observed usage from the same
// list, the NICs from the config, and the addresses read from the
// running container (#97). Several NICs show as comma lists in netN
// order; status in -o yaml carries the same values unabridged.
func (h *Handler) Columns(bool) []printer.Column {
	ct := func(o printer.Object) *LinuxContainer { return o.(*LinuxContainer) }
	running := func(o printer.Object) bool { return ct(o).Status.State == "running" }
	usage := func(f func(*Status) uint64) func(printer.Object) string {
		return func(o printer.Object) string {
			if !running(o) {
				return "-"
			}
			return guestnet.Bytes(f(ct(o).Status))
		}
	}
	return []printer.Column{
		{Name: "NAME", Extract: func(o printer.Object) string { return ct(o).Metadata.Name }},
		{Name: "VMID", Extract: func(o printer.Object) string { return fmt.Sprintf("%d", ct(o).Status.VMID) }},
		{Name: "NODE", Extract: func(o printer.Object) string { return ct(o).Status.Node }},
		{Name: "STATUS", Extract: func(o printer.Object) string { return ct(o).Status.State }},
		{Name: "vCPUS", Extract: func(o printer.Object) string { return fmt.Sprintf("%d", ct(o).Status.VCPUs) }},
		{Name: "MEMORY", Extract: func(o printer.Object) string { return fmt.Sprintf("%dMi", ct(o).Status.MaxMem>>20) }},
		{Name: "UPTIME", WideOnly: true, Extract: func(o printer.Object) string { return formatUptime(ct(o).Status.Uptime) }},
		{Name: "CPU%", WideOnly: true, Extract: func(o printer.Object) string {
			if !running(o) {
				return "-"
			}
			return fmt.Sprintf("%.0f%%", ct(o).Status.CPU*100)
		}},
		{Name: "MEM-USED", WideOnly: true, Extract: usage(func(s *Status) uint64 { return s.MemoryUsed })},
		{Name: "DISK", WideOnly: true, Extract: func(o printer.Object) string { return diskCell(ct(o).Status) }},
		{Name: "NETIN", WideOnly: true, Extract: usage(func(s *Status) uint64 { return s.NetIn })},
		{Name: "NETOUT", WideOnly: true, Extract: usage(func(s *Status) uint64 { return s.NetOut })},
		{Name: "HA", WideOnly: true, Extract: func(o printer.Object) string { return guestnet.OrDash(ct(o).Status.HA) }},
		{Name: "LOCK", WideOnly: true, Extract: func(o printer.Object) string { return guestnet.OrDash(ct(o).Status.Lock) }},
		{Name: "POOL", WideOnly: true, Extract: func(o printer.Object) string { return guestnet.OrDash(ct(o).Status.Pool) }},
		{Name: "TEMPLATE", WideOnly: true, Extract: func(o printer.Object) string {
			if ct(o).Status.Template {
				return "true"
			}
			return "-"
		}},
		{Name: "IP", WideOnly: true, Extract: func(o printer.Object) string { return ct(o).ipCell() }},
		{Name: "MAC", WideOnly: true, Extract: ctNICs(func(n NetworkStatus) string { return n.MACAddress })},
		{Name: "BRIDGE", WideOnly: true, Extract: ctNICs(func(n NetworkStatus) string { return n.Bridge })},
		{Name: "VLAN", WideOnly: true, Extract: ctNICs(func(n NetworkStatus) string {
			if n.VLAN <= 0 {
				return ""
			}
			return fmt.Sprintf("%d", n.VLAN)
		})},
		{Name: "FW", WideOnly: true, Extract: ctNICs(func(n NetworkStatus) string { return onOff(n.Firewall) })},
		{Name: "TAGS", WideOnly: true, Extract: func(o printer.Object) string { return strings.Join(ct(o).Spec.Tags, ",") }},
	}
}

// ctNICs renders one NIC property per NIC, joined in netN order. A
// failed config read shows its reason instead.
func ctNICs(field func(NetworkStatus) string) func(printer.Object) string {
	return func(o printer.Object) string {
		c := o.(*LinuxContainer)
		if c.configErr != nil {
			return guestnet.Reason(c.configErr)
		}
		values := make([]string, len(c.Status.Networks))
		for i, n := range c.Status.Networks {
			values[i] = field(n)
		}
		return guestnet.Join(values)
	}
}

// ipCell is the IP column: addresses, or why there are none.
func (ct *LinuxContainer) ipCell() string {
	switch {
	case ct.configErr != nil:
		return guestnet.Reason(ct.configErr)
	case ct.network == nil:
		return "-"
	}
	return guestnet.Cell(ct.Status.IPAddresses, ct.Status.IPAddressesFrom == guestnet.FromConfig, ct.network.err)
}

// diskCell shows used/size when the node reports the used part, which
// it does for containers.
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

// List implements resource.Handler. Without opts.Detail the objects
// are built from the cluster resource list alone (one API call), which
// is all the default table needs. With it, each container's config is
// read, and its interfaces while it runs, in parallel (#96): the yaml
// and json forms then round-trip into apply like the named form.
func (h *Handler) List(ctx context.Context, c api.Client, opts resource.ReadOptions) ([]printer.Object, error) {
	guests, err := c.ListGuests(ctx)
	if err != nil {
		return nil, err
	}
	var summaries []api.GuestSummary
	for _, g := range guests {
		if g.Type == "lxc" {
			summaries = append(summaries, g)
		}
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].VMID < summaries[j].VMID })

	cts := make([]*LinuxContainer, len(summaries))
	if opts.Detail {
		resource.ForEach(ctx, len(summaries), opts.Concurrency, func(ctx context.Context, i int) {
			cts[i] = readDetail(ctx, c, summaries[i])
		})
		if opts.RequireConfig {
			var errs []error
			for _, obj := range cts {
				if obj.configErr != nil {
					errs = append(errs, fmt.Errorf("linuxcontainer %q (vmid %d): config not read, so its spec cannot be printed: %w",
						obj.Metadata.Name, obj.Status.VMID, obj.configErr))
				}
			}
			if err := errors.Join(errs...); err != nil {
				return nil, err
			}
		}
	} else {
		for i, g := range summaries {
			cts[i] = newLinuxContainerFromSummary(g)
		}
	}

	objs := make([]printer.Object, len(cts))
	for i, ct := range cts {
		objs[i] = ct
	}
	return objs, nil
}

// Get implements resource.Handler. The returned object round-trips:
// `get ct x -o yaml | pvectl apply -f -` applies as unchanged. With
// opts.Detail the container's interfaces are read as well.
func (h *Handler) Get(ctx context.Context, c api.Client, name string, opts resource.ReadOptions) (printer.Object, error) {
	summary, err := h.findLxc(ctx, c, name)
	if err != nil {
		return nil, err
	}
	cfg, err := c.LxcConfig(ctx, refOf(summary))
	if err != nil {
		return nil, err
	}
	ct := newLinuxContainerFromConfig(*summary, cfg)
	if opts.Detail {
		ct.readNetwork(ctx, c, *summary, cfg)
	}
	return ct, nil
}

// Delete implements resource.Deleter.
func (h *Handler) Delete(ctx context.Context, c api.Client, name string) error {
	summary, err := h.findLxc(ctx, c, name)
	if err != nil {
		return err
	}
	ref := refOf(summary)
	// PVE refuses to destroy a running container with a bare 500
	// ("container is running"); say how to get past it instead (#112).
	// status/current, not the cluster row, which lags behind a recent
	// start or stop (#109).
	status, err := c.GuestStatus(ctx, ref)
	if err != nil {
		return err
	}
	if status == "running" {
		return fmt.Errorf("linuxcontainer %q is running — stop it first (pvectl stop lxc %s)", name, name)
	}
	return c.DeleteGuest(ctx, ref)
}

// Start implements resource.Starter.
func (h *Handler) Start(ctx context.Context, c api.Client, name string) error {
	summary, err := h.findLxc(ctx, c, name)
	if err != nil {
		return err
	}
	return c.StartGuest(ctx, refOf(summary))
}

// Stop implements resource.Stopper.
func (h *Handler) Stop(ctx context.Context, c api.Client, name string) error {
	summary, err := h.findLxc(ctx, c, name)
	if err != nil {
		return err
	}
	return c.StopGuest(ctx, refOf(summary))
}

// Describe implements resource.Handler.
func (h *Handler) Describe(ctx context.Context, c api.Client, name string, w io.Writer) error {
	obj, err := h.Get(ctx, c, name, resource.ReadOptions{Detail: true})
	if err != nil {
		return err
	}
	ct := obj.(*LinuxContainer)
	s := ct.Spec

	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	p := func(format string, args ...any) { fmt.Fprintf(tw, format+"\n", args...) } //nolint:errcheck // buffered writer, flushed below

	p("Name:\t%s", ct.Metadata.Name)
	p("Kind:\t%s", ct.Kind)
	p("VMID:\t%d", ct.Status.VMID)
	p("Node:\t%s", ct.Status.Node)
	p("Status:\t%s", ct.Status.State)
	if ct.Status.Uptime > 0 {
		p("Uptime:\t%s", formatUptime(ct.Status.Uptime))
	}
	p("Unprivileged:\t%t", s.Unprivileged != nil && *s.Unprivileged)
	if s.Resources.Cores > 0 {
		p("Cores:\t%d", s.Resources.Cores)
	}
	p("Memory:\t%d MB", s.Resources.Memory)
	describeUsage(p, ct.Status)
	if s.Resources.Swap != nil {
		p("Swap:\t%d MB", *s.Resources.Swap)
	}
	if s.Description != "" {
		p("Description:\t%s", s.Description)
	}
	if s.RootFS != nil {
		p("RootFS:\t%s %s", s.RootFS.Storage, s.RootFS.Size)
	}
	if len(s.MountPoints) > 0 {
		p("MountPoints:\t")
		for _, mp := range s.MountPoints {
			p("  %s:\t%s %s at %s", mp.Name, mp.Storage, mp.Size, mp.Path)
		}
	}
	describeNetworks(p, ct)
	if s.Nameserver != "" {
		p("Nameserver:\t%s", s.Nameserver)
	}
	if opts := featureOpts(s.Features); len(opts) > 0 {
		p("Features:\t%s", joinOpts(opts))
	}
	if s.StartOnBoot != nil {
		p("StartOnBoot:\t%t", *s.StartOnBoot)
	}
	if len(s.Tags) > 0 {
		p("Tags:\t%s", strings.Join(s.Tags, ", "))
	}
	return tw.Flush()
}

// findLxc resolves a container by name among the lxc guests only, so a
// VM with the same name never interferes (ADR-010 §1). When no
// container matches but another kind of guest does, the not-found error
// says so.
func (h *Handler) findLxc(ctx context.Context, c api.Client, name string) (*api.GuestSummary, error) {
	guests, err := c.ListGuests(ctx)
	if err != nil {
		return nil, err
	}
	var matches []api.GuestSummary
	otherType := ""
	for _, g := range guests {
		if g.Name != name {
			continue
		}
		if g.Type == "lxc" {
			matches = append(matches, g)
		} else if otherType == "" {
			otherType = g.Type
		}
	}
	if len(matches) == 0 {
		if matches, err = namelessByConfig(ctx, c, guests, name); err != nil {
			return nil, err
		}
	}
	if len(matches) == 0 {
		// Created a moment ago: no row at all yet (#119).
		if matches, err = api.NamedOnNodes(ctx, c, "lxc", name); err != nil {
			return nil, err
		}
	}
	log := verbose.FromContext(ctx)
	switch {
	case len(matches) == 1:
		log.Logf(verbose.LevelResolve, "resolved linuxcontainer %q to vmid %d on node %s",
			name, matches[0].VMID, matches[0].Node)
		return &matches[0], nil
	case len(matches) > 1:
		ids := make([]string, len(matches))
		for i, m := range matches {
			ids[i] = fmt.Sprintf("%d (node %s)", m.VMID, m.Node)
		}
		return nil, fmt.Errorf("linuxcontainer %q matches vmids %s; identify it by spec.vmid: %w",
			name, strings.Join(ids, ", "), api.ErrAmbiguousName)
	case otherType == "qemu":
		return nil, fmt.Errorf("linuxcontainer %q: %w (a VirtualMachine has that name: use `vm` instead of `ct`)",
			name, api.ErrNotFound)
	case otherType != "":
		return nil, fmt.Errorf("linuxcontainer %q: %w (a %s guest has that name)", name, api.ErrNotFound, otherType)
	default:
		log.Logf(verbose.LevelResolve, "no linuxcontainer named %q among %d cluster guests", name, len(guests))
		return nil, fmt.Errorf("linuxcontainer %q: %w", name, api.ErrNotFound)
	}
}

// namelessByConfig returns the containers whose cluster row has no name
// yet but whose config carries name as the hostname. A container
// created moments ago is listed without a name until pvestatd catches
// up (#116), so a lookup by name that matched no row asks the nameless
// rows' configs. A row whose container is gone by the time its config
// is read is skipped.
func namelessByConfig(ctx context.Context, c api.Client, guests []api.GuestSummary, name string) ([]api.GuestSummary, error) {
	var matches []api.GuestSummary
	for i := range guests {
		if guests[i].Name != "" || guests[i].Type != "lxc" {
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

func refOf(g *api.GuestSummary) *api.GuestRef {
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

// describeUsage prints what the node observes about the container.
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

// describeNetworks prints every NIC: the configured addressing from the
// spec next to what the hypervisor holds (MAC, firewall, limits), then
// the addresses read from the container, or the reason there are none.
func describeNetworks(p func(string, ...any), ct *LinuxContainer) {
	st := ct.Status
	spec := map[string]Network{}
	for _, n := range ct.Spec.Networks {
		spec[n.Name] = n
	}
	if len(st.Networks) > 0 {
		p("Networks:\t")
		for _, n := range st.Networks {
			line := fmt.Sprintf("  %s:\t%s", n.Name, n.Interface)
			if n.MACAddress != "" {
				line += " mac=" + n.MACAddress
			}
			line += " bridge=" + n.Bridge
			if sn := spec[n.Name]; sn.IP != "" {
				line += " ip=" + sn.IP
				if sn.GW != "" {
					line += " gw=" + sn.GW
				}
			}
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
			if n.LinkDown {
				line += " link=down"
			}
			p("%s", line)
		}
	}
	if st.ConfigError != "" {
		p("Config:\tnot read: %s", st.ConfigError)
	}
	if ct.network == nil {
		return
	}
	switch {
	case len(st.IPAddresses) > 0 && st.IPAddressesFrom == guestnet.FromConfig:
		p("IP Addresses:\t%s (from the config: the container's interfaces could not be read)", strings.Join(st.IPAddresses, ", "))
	case len(st.IPAddresses) > 0:
		p("IP Addresses:\t%s", strings.Join(st.IPAddresses, ", "))
	default:
		p("IP Addresses:\t%s", guestnet.Cell(nil, false, ct.network.err))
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
