package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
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

// Handler implements resource.Handler for Storage. It implements none
// of the writing capabilities (ADR-006 §5).
type Handler struct{}

// Interface guards.
var (
	_ resource.Handler     = (*Handler)(nil)
	_ resource.MultiGetter = (*Handler)(nil)
)

// NewHandler returns the Storage handler.
func NewHandler() *Handler { return &Handler{} }

// GVK implements resource.Handler.
func (h *Handler) GVK() runtime.GVK { return GroupVersionKind }

// Aliases implements resource.Handler. "sto" is the short name: "st"
// reads as start or status next to pvectl's verbs, and "sc" is
// kubectl's StorageClass, a different idea.
func (h *Handler) Aliases() []string { return []string{"storage", "storages", "sto"} }

// The content types whose volumes are listed: what osTemplate.volid and
// an ISO drive take.
const (
	contentTemplate = "vztmpl"
	contentISO      = "iso"
)

var (
	// errOffline marks a node the API cannot proxy to: it is not asked.
	errOffline = errors.New("node is not online")
	// errInactive marks a storage the node cannot reach right now.
	errInactive = errors.New("storage is not active on this node")
)

// Columns implements resource.Handler. The default columns come from
// each node's storage list; the volume counts cost one content read per
// storage that takes templates or ISO images, and show only with -o wide.
func (h *Handler) Columns(bool) []printer.Column {
	st := func(o printer.Object) *Storage { return o.(*Storage) }
	cell := func(f func(*Storage) string) func(printer.Object) string {
		return func(o printer.Object) string {
			s := st(o)
			if s.readErr != nil {
				return "-"
			}
			return f(s)
		}
	}
	return []printer.Column{
		{Name: "NAME", Extract: func(o printer.Object) string {
			if s := st(o); s.readErr != nil {
				return reason(s.readErr)
			}
			return st(o).Metadata.Name
		}},
		{Name: "NODE", Extract: func(o printer.Object) string { return st(o).Status.Node }},
		{Name: "TYPE", Extract: cell(func(s *Storage) string { return s.Status.Type })},
		{Name: "CONTENT", Extract: cell(func(s *Storage) string { return guestnet.OrDash(strings.Join(s.Status.Content, ",")) })},
		{Name: "STATUS", Extract: cell(func(s *Storage) string { return state(s.Status) })},
		{Name: "USED/TOTAL", Extract: cell(func(s *Storage) string {
			if !s.Status.Active {
				return "-"
			}
			return guestnet.Bytes(s.Status.UsedBytes) + "/" + guestnet.Bytes(s.Status.TotalBytes)
		})},
		{Name: "SHARED", WideOnly: true, Extract: cell(func(s *Storage) string {
			if s.Status.Shared {
				return "yes"
			}
			return "no"
		})},
		{Name: "AVAIL", WideOnly: true, Extract: cell(func(s *Storage) string {
			if !s.Status.Active {
				return "-"
			}
			return guestnet.Bytes(s.Status.AvailBytes)
		})},
		{Name: "TEMPLATES", WideOnly: true, Extract: cell(func(s *Storage) string { return s.countCell(contentTemplate) })},
		{Name: "ISOS", WideOnly: true, Extract: cell(func(s *Storage) string { return s.countCell(contentISO) })},
	}
}

// state is the STATUS cell.
func state(s *Status) string {
	switch {
	case !s.Enabled:
		return "disabled"
	case s.Active:
		return "active"
	default:
		return "inactive"
	}
}

// countCell counts the volumes of one content type, or says why there
// is no count: "-" when the storage does not take that content.
func (s *Storage) countCell(content string) string {
	switch {
	case !slices.Contains(s.Status.Content, content) || !s.volumesRead:
		return "-"
	case s.volumesErr != nil:
		return reason(s.volumesErr)
	}
	n := 0
	for _, v := range s.Status.Volumes {
		if v.Content == content {
			n++
		}
	}
	return fmt.Sprintf("%d", n)
}

// reason is the short table cell for a read that failed.
func reason(err error) string {
	switch {
	case errors.Is(err, errOffline):
		return "<offline>"
	case errors.Is(err, errInactive):
		return "<inactive>"
	case errors.Is(err, api.ErrForbidden):
		return "<forbidden>"
	case errors.Is(err, context.DeadlineExceeded):
		return "<timeout>"
	default:
		return "<error>"
	}
}

// List implements resource.Handler. Rows are sorted by storage name,
// then node.
func (h *Handler) List(ctx context.Context, c api.Client, opts resource.ReadOptions) ([]printer.Object, error) {
	rows, failed, err := readRows(ctx, c, opts)
	if err != nil {
		return nil, err
	}
	if err := failedErr(failed, opts); err != nil {
		return nil, err
	}
	return finish(ctx, c, rows, failed, opts), nil
}

// GetAll implements resource.MultiGetter: every node's storage with the
// name.
func (h *Handler) GetAll(ctx context.Context, c api.Client, name string, opts resource.ReadOptions) ([]printer.Object, error) {
	rows, failed, err := readRows(ctx, c, opts)
	if err != nil {
		return nil, err
	}
	var matches []*Storage
	names := map[string]bool{}
	for _, r := range rows {
		names[r.Metadata.Name] = true
		if r.Metadata.Name == name {
			matches = append(matches, r)
		}
	}
	if len(matches) == 0 {
		known := make([]string, 0, len(names))
		for n := range names {
			known = append(known, n)
		}
		sort.Strings(known)
		var errs []error
		for _, f := range failed {
			if !errors.Is(f.Err, errOffline) {
				errs = append(errs, f)
			}
		}
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "no storage named %q among %d node storages", name, len(rows))
		if len(errs) > 0 {
			return nil, fmt.Errorf("storage %q: %w on the nodes that could be read (storages: %s); not read: %w",
				name, api.ErrNotFound, strings.Join(known, ", "), errors.Join(errs...))
		}
		return nil, fmt.Errorf("storage %q: %w (storages: %s)", name, api.ErrNotFound, strings.Join(known, ", "))
	}
	if err := failedErr(failed, opts); err != nil {
		return nil, err
	}
	return finish(ctx, c, matches, failed, opts), nil
}

// Get implements resource.Handler. A name several nodes share is
// ambiguous here; the get command uses GetAll, which prints them all.
func (h *Handler) Get(ctx context.Context, c api.Client, name string, opts resource.ReadOptions) (printer.Object, error) {
	objs, err := h.GetAll(ctx, c, name, opts)
	if err != nil {
		return nil, err
	}
	var found []*Storage
	for _, o := range objs {
		if s := o.(*Storage); s.readErr == nil {
			found = append(found, s)
		}
	}
	if len(found) != 1 {
		nodes := make([]string, len(found))
		for i, s := range found {
			nodes[i] = s.Status.Node
		}
		return nil, fmt.Errorf("storage %q is on nodes %s: %w", name, strings.Join(nodes, ", "), api.ErrAmbiguousName)
	}
	return found[0], nil
}

// Describe implements resource.Handler: one block per node that has the
// storage, with the templates and ISO images on it.
func (h *Handler) Describe(ctx context.Context, c api.Client, name string, w io.Writer) error {
	objs, err := h.GetAll(ctx, c, name, resource.ReadOptions{Detail: true, Table: true})
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	p := func(format string, args ...any) { fmt.Fprintf(tw, format+"\n", args...) } //nolint:errcheck // buffered writer, flushed below

	for i, o := range objs {
		s := o.(*Storage)
		st := s.Status
		if i > 0 {
			p("")
		}
		p("Name:\t%s", name)
		p("Kind:\t%s", KindName)
		p("Node:\t%s", st.Node)
		if s.readErr != nil {
			if errors.Is(s.readErr, errOffline) {
				p("Status:\tnot read: the node is offline")
			} else {
				p("Status:\tnot read: %v", s.readErr)
			}
			continue
		}
		p("Type:\t%s", st.Type)
		p("Content:\t%s", strings.Join(st.Content, ", "))
		p("Status:\t%s", state(st))
		p("Shared:\t%t", st.Shared)
		if st.Active {
			p("Usage:\t%s of %s (%s available)", guestnet.Bytes(st.UsedBytes), guestnet.Bytes(st.TotalBytes), guestnet.Bytes(st.AvailBytes))
		}
		describeVolumes(p, s, contentTemplate, "Templates (vztmpl)")
		describeVolumes(p, s, contentISO, "ISO images")
	}
	return tw.Flush()
}

// describeVolumes lists the volumes of one content type, if the storage
// takes it.
func describeVolumes(p func(string, ...any), s *Storage, content, title string) {
	if !slices.Contains(s.Status.Content, content) {
		return
	}
	if s.volumesErr != nil {
		if errors.Is(s.volumesErr, errInactive) {
			p("%s:\tnot read: the storage is not active on this node", title)
		} else {
			p("%s:\tnot read: %v", title, s.volumesErr)
		}
		return
	}
	var vols []Volume
	for _, v := range s.Status.Volumes {
		if v.Content == content {
			vols = append(vols, v)
		}
	}
	if len(vols) == 0 {
		p("%s:\t<none>", title)
		return
	}
	// No tab on the volume lines: a long volid would otherwise widen
	// the label column of the whole block.
	p("%s:", title)
	for _, v := range vols {
		p("  %s  %s", v.VolID, guestnet.Bytes(v.SizeBytes))
	}
}

// nodeFailure is a node whose storage list could not be read.
type nodeFailure struct {
	Node string
	Err  error
}

func (f nodeFailure) Error() string { return fmt.Sprintf("node %s: %v", f.Node, f.Err) }
func (f nodeFailure) Unwrap() error { return f.Err }

// readRows reads every online node's storage list, in parallel (#96),
// and returns the rows sorted by name then node, and the nodes that
// could not be read, sorted by name.
func readRows(ctx context.Context, c api.Client, opts resource.ReadOptions) ([]*Storage, []nodeFailure, error) {
	nodes, err := c.ListNodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Name < nodes[j].Name })

	lists := make([][]api.StorageSummary, len(nodes))
	errs := make([]error, len(nodes))
	resource.ForEach(ctx, len(nodes), opts.Concurrency, func(ctx context.Context, i int) {
		if nodes[i].Status != "online" {
			errs[i] = errOffline
			return
		}
		lists[i], errs[i] = c.ListStorage(ctx, nodes[i].Name)
	})

	var rows []*Storage
	var failed []nodeFailure
	for i, n := range nodes {
		if errs[i] != nil {
			verbose.FromContext(ctx).Logf(verbose.LevelResolve, "node %s: storages not read: %v", n.Name, errs[i])
			failed = append(failed, nodeFailure{Node: n.Name, Err: errs[i]})
			continue
		}
		for _, s := range lists[i] {
			rows = append(rows, newStorage(n.Name, s))
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Metadata.Name != rows[j].Metadata.Name {
			return rows[i].Metadata.Name < rows[j].Metadata.Name
		}
		return rows[i].Status.Node < rows[j].Status.Node
	})
	return rows, failed, nil
}

// failedErr fails the outputs that cannot show a placeholder row when a
// node refused or failed the read. An offline node is left out of them:
// "get node" shows it as offline.
func failedErr(failed []nodeFailure, opts resource.ReadOptions) error {
	if opts.Table {
		return nil
	}
	var errs []error
	for _, f := range failed {
		if !errors.Is(f.Err, errOffline) {
			errs = append(errs, f)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("storages could not be read on every node, so the list would be incomplete: %w", errors.Join(errs...))
}

// finish reads the volumes when asked, and for a table appends one row
// per node that could not be read.
func finish(ctx context.Context, c api.Client, rows []*Storage, failed []nodeFailure, opts resource.ReadOptions) []printer.Object {
	if opts.Detail {
		resource.ForEach(ctx, len(rows), opts.Concurrency, func(ctx context.Context, i int) {
			rows[i].readVolumes(ctx, c)
		})
	}
	objs := make([]printer.Object, 0, len(rows)+len(failed))
	for _, r := range rows {
		objs = append(objs, r)
	}
	if opts.Table {
		for _, f := range failed {
			objs = append(objs, &Storage{
				TypeMeta: runtime.TypeMeta{APIVersion: APIVersion, Kind: KindName},
				Status:   &Status{Node: f.Node},
				readErr:  f.Err,
			})
		}
	}
	return objs
}

func newStorage(node string, s api.StorageSummary) *Storage {
	var content []string
	for _, c := range strings.Split(s.Content, ",") {
		if c = strings.TrimSpace(c); c != "" {
			content = append(content, c)
		}
	}
	sort.Strings(content)
	return &Storage{
		TypeMeta: runtime.TypeMeta{APIVersion: APIVersion, Kind: KindName},
		Metadata: runtime.ObjectMeta{Name: s.Name},
		Status: &Status{
			Node:       node,
			Type:       s.Type,
			Content:    content,
			Active:     s.Active,
			Enabled:    s.Enabled,
			Shared:     s.Shared,
			UsedBytes:  s.Used,
			TotalBytes: s.Total,
			AvailBytes: s.Avail,
		},
	}
}

// readVolumes lists the templates and ISO images on the storage. A
// storage that takes neither is not asked, nor is one the node cannot
// reach: the API could only answer that it is offline.
func (s *Storage) readVolumes(ctx context.Context, c api.Client) {
	st := s.Status
	if !slices.Contains(st.Content, contentTemplate) && !slices.Contains(st.Content, contentISO) {
		return
	}
	s.volumesRead = true
	if !st.Active {
		s.volumesErr = errInactive
		return
	}
	// One read of the whole content rather than one per type: the
	// endpoint filters by a single type only.
	vols, err := c.StorageContent(ctx, st.Node, s.Metadata.Name, "")
	if err != nil {
		s.volumesErr = err
		st.VolumesError = err.Error()
		verbose.FromContext(ctx).Logf(verbose.LevelResolve, "storage %s on %s: volumes not read: %v", s.Metadata.Name, st.Node, err)
		return
	}
	for _, v := range vols {
		if v.Content != contentTemplate && v.Content != contentISO {
			continue
		}
		st.Volumes = append(st.Volumes, Volume{VolID: v.VolID, Content: v.Content, Format: v.Format, SizeBytes: v.Size})
	}
	sort.Slice(st.Volumes, func(i, j int) bool {
		if st.Volumes[i].Content != st.Volumes[j].Content {
			return st.Volumes[i].Content > st.Volumes[j].Content // vztmpl before iso
		}
		return st.Volumes[i].VolID < st.Volumes[j].VolID
	})
}
