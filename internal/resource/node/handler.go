package node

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

// Handler implements resource.Handler for Node. It implements none of
// the writing capabilities (ADR-006 §5).
type Handler struct{}

var _ resource.Handler = (*Handler)(nil)

// NewHandler returns the Node handler.
func NewHandler() *Handler { return &Handler{} }

// GVK implements resource.Handler.
func (h *Handler) GVK() runtime.GVK { return GroupVersionKind }

// Aliases implements resource.Handler. "no" is kubectl's short name
// for nodes.
func (h *Handler) Aliases() []string { return []string{"node", "nodes", "no"} }

// errOffline marks a node the API cannot proxy to: it is not asked.
var errOffline = errors.New("node is not online")

// Columns implements resource.Handler. The default columns come from
// GET /nodes alone; BRIDGES costs one read per online node and is shown
// only with -o wide (#97).
func (h *Handler) Columns(bool) []printer.Column {
	node := func(o printer.Object) *Node { return o.(*Node) }
	online := func(o printer.Object) bool { return node(o).Status.State == "online" }
	return []printer.Column{
		{Name: "NAME", Extract: func(o printer.Object) string { return node(o).Metadata.Name }},
		{Name: "STATUS", Extract: func(o printer.Object) string { return node(o).Status.State }},
		{Name: "CORES", Extract: func(o printer.Object) string {
			if !online(o) {
				return "-"
			}
			return coresCell(node(o).Status.Cores)
		}},
		{Name: "CPU%", Extract: func(o printer.Object) string {
			if !online(o) {
				return "-"
			}
			return percentCell(node(o).Status.CPU)
		}},
		{Name: "MEMORY", Extract: func(o printer.Object) string {
			if !online(o) {
				return "-"
			}
			st := node(o).Status
			if st.MemoryUsed == nil && st.MaxMem == nil {
				return "-"
			}
			return bytesCell(st.MemoryUsed) + "/" + bytesCell(st.MaxMem)
		}},
		{Name: "UPTIME", Extract: func(o printer.Object) string { return uptimeCell(node(o).Status.Uptime) }},
		{Name: "BRIDGES", WideOnly: true, Extract: func(o printer.Object) string { return node(o).bridgesCell() }},
	}
}

// bridgesCell is the BRIDGES column: the names, or why there are none.
func (n *Node) bridgesCell() string {
	switch {
	case !n.bridgesRead:
		return "-"
	case n.bridgesErr != nil:
		return reason(n.bridgesErr)
	case len(n.Status.Bridges) == 0:
		return "<none>"
	}
	names := make([]string, len(n.Status.Bridges))
	for i, b := range n.Status.Bridges {
		names[i] = b.Name
	}
	return strings.Join(names, ",")
}

// reason is the short table cell for a read that failed.
func reason(err error) string {
	switch {
	case errors.Is(err, errOffline):
		return "<offline>"
	case errors.Is(err, api.ErrForbidden):
		return "<forbidden>"
	case errors.Is(err, context.DeadlineExceeded):
		return "<timeout>"
	default:
		return "<error>"
	}
}

// List implements resource.Handler. Rows are sorted by name. With
// opts.Detail each online node's bridges are read too, in parallel
// (#96).
func (h *Handler) List(ctx context.Context, c api.Client, opts resource.ReadOptions) ([]printer.Object, error) {
	summaries, err := c.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].Name < summaries[j].Name })
	nodes := make([]*Node, len(summaries))
	for i, s := range summaries {
		nodes[i] = newNode(s)
	}
	if opts.Detail {
		resource.ForEach(ctx, len(nodes), opts.Concurrency, func(ctx context.Context, i int) {
			nodes[i].readBridges(ctx, c)
		})
	}
	objs := make([]printer.Object, len(nodes))
	for i, n := range nodes {
		objs[i] = n
	}
	return objs, nil
}

// Get implements resource.Handler.
func (h *Handler) Get(ctx context.Context, c api.Client, name string, opts resource.ReadOptions) (printer.Object, error) {
	summaries, err := c.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(summaries))
	for _, s := range summaries {
		if s.Name == name {
			n := newNode(s)
			if opts.Detail {
				n.readBridges(ctx, c)
			}
			return n, nil
		}
		names = append(names, s.Name)
	}
	sort.Strings(names)
	verbose.FromContext(ctx).Logf(verbose.LevelResolve, "no node named %q among %d nodes", name, len(summaries))
	return nil, fmt.Errorf("node %q: %w (nodes: %s)", name, api.ErrNotFound, strings.Join(names, ", "))
}

// Describe implements resource.Handler.
func (h *Handler) Describe(ctx context.Context, c api.Client, name string, w io.Writer) error {
	obj, err := h.Get(ctx, c, name, resource.ReadOptions{Detail: true})
	if err != nil {
		return err
	}
	n := obj.(*Node)
	st := n.Status

	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	p := func(format string, args ...any) { fmt.Fprintf(tw, format+"\n", args...) } //nolint:errcheck // buffered writer, flushed below

	p("Name:\t%s", n.Metadata.Name)
	p("Kind:\t%s", n.Kind)
	p("Status:\t%s", st.State)
	if st.State == "online" {
		cpu, memory := "-", "-"
		if st.CPU != nil || st.Cores != nil {
			cpu = fmt.Sprintf("%s of %s cores", percentCell(st.CPU), coresCell(st.Cores))
		}
		if st.MemoryUsed != nil || st.MaxMem != nil {
			memory = bytesCell(st.MemoryUsed) + " of " + bytesCell(st.MaxMem)
		}
		p("CPU:\t%s", cpu)
		p("Memory:\t%s", memory)
		p("Uptime:\t%s", uptimeCell(st.Uptime))
	}
	switch {
	case st.BridgesError != "":
		p("Bridges:\tnot read: %s", st.BridgesError)
	case errors.Is(n.bridgesErr, errOffline):
		p("Bridges:\tnot read: the node is %s", st.State)
	case len(st.Bridges) == 0:
		p("Bridges:\t<none>")
	default:
		p("Bridges:\t")
		for _, b := range st.Bridges {
			line := fmt.Sprintf("  %s:\t%s", b.Name, b.Type)
			for _, cidr := range []string{b.CIDR, b.CIDR6} {
				if cidr != "" {
					line += " " + cidr
				}
			}
			if !b.Active {
				line += " (inactive)"
			}
			p("%s", line)
		}
	}
	return tw.Flush()
}

func newNode(s api.NodeSummary) *Node {
	return &Node{
		TypeMeta: runtime.TypeMeta{APIVersion: APIVersion, Kind: KindName},
		Metadata: runtime.ObjectMeta{Name: s.Name},
		Status: &Status{
			State:      s.Status,
			Uptime:     s.Uptime,
			CPU:        s.CPU,
			Cores:      s.MaxCPU,
			MemoryUsed: s.Mem,
			MaxMem:     s.MaxMem,
		},
	}
}

// readBridges reads the node's bridges into status. An offline node is
// not asked: the API could only answer that it cannot reach it.
func (n *Node) readBridges(ctx context.Context, c api.Client) {
	n.bridgesRead = true
	if n.Status.State != "online" {
		n.bridgesErr = errOffline
		return
	}
	ifs, err := c.NodeNetwork(ctx, n.Metadata.Name, "any_bridge")
	if err != nil {
		n.bridgesErr = err
		n.Status.BridgesError = err.Error()
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "node %s: bridges not read: %v", n.Metadata.Name, err)
		return
	}
	for _, ifc := range ifs {
		n.Status.Bridges = append(n.Status.Bridges, Bridge{
			Name: ifc.Name, Type: ifc.Type, CIDR: ifc.CIDR, CIDR6: ifc.CIDR6, Active: ifc.Active,
		})
	}
	sort.Slice(n.Status.Bridges, func(i, j int) bool { return n.Status.Bridges[i].Name < n.Status.Bridges[j].Name })
}

// The cells below show "-" for a value the cluster did not report,
// which is not the same as 0.
func coresCell(v *int) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%d", *v)
}

func percentCell(v *float64) string {
	if v == nil {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", *v*100)
}

func bytesCell(v *uint64) string {
	if v == nil {
		return "-"
	}
	return guestnet.Bytes(*v)
}

func uptimeCell(v *int64) string {
	if v == nil {
		return "-"
	}
	return formatUptime(*v)
}

// formatUptime renders seconds as "3d4h", "2h5m", or "42s", as the
// guest kinds do.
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
