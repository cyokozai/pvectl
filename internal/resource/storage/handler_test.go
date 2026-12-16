package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/printer"
	"github.com/cyokozai/pvectl/internal/resource"
)

const (
	debianTmpl = "local:vztmpl/debian-12-standard_12.7-1_amd64.tar.zst"
	debianISO  = "local:iso/debian-12.4.0-amd64-netinst.iso"
	alpineTmpl = "local:vztmpl/alpine-3.20-default_20240908_amd64.tar.xz"
)

var errForbidden = fmt.Errorf("%w: reading storages of node pve4", api.ErrForbidden)

func seededFake() *apitest.Fake {
	f := &apitest.Fake{
		Nodes: []api.NodeSummary{
			{Name: "pve1", Status: "online"},
			{Name: "pve2", Status: "online"},
			{Name: "pve3", Status: "offline"},
			{Name: "pve4", Status: "online"},
		},
		Storages: map[string][]api.StorageSummary{
			"pve1": {
				{Name: "local", Type: "dir", Content: "vztmpl,iso,backup", Active: true, Enabled: true, Used: 10 << 30, Total: 100 << 30, Avail: 90 << 30},
				{Name: "local-lvm", Type: "lvmthin", Content: "images,rootdir", Active: true, Enabled: true, Used: 1 << 30, Total: 50 << 30, Avail: 49 << 30},
				{Name: "nfs", Type: "nfs", Content: "iso", Active: true, Enabled: true, Shared: true, Used: 2 << 40, Total: 4 << 40, Avail: 2 << 40},
			},
			"pve2": {
				{Name: "local", Type: "dir", Content: "iso,vztmpl", Active: true, Enabled: true, Used: 5 << 30, Total: 100 << 30, Avail: 95 << 30},
				{Name: "nfs", Type: "nfs", Content: "iso", Shared: true, Enabled: true},
			},
		},
		StorageErr: map[string]error{
			"pve3": errors.New("must not be asked: offline"),
			"pve4": errForbidden,
		},
		ContentErr: map[string]error{
			"pve1/nfs": fmt.Errorf("%w: reading content of storage nfs on pve1", api.ErrForbidden),
		},
		Volumes: map[string][]api.StorageVolume{
			"pve1/local": {
				{VolID: debianTmpl, Content: "vztmpl", Format: "tzst", Size: 126 << 20},
				{VolID: debianISO, Content: "iso", Format: "iso", Size: 600 << 20},
				{VolID: "local:backup/vzdump-lxc-200.tar.zst", Content: "backup", Format: "tzst", Size: 1 << 30},
			},
			"pve2/local": {
				{VolID: alpineTmpl, Content: "vztmpl", Format: "txz", Size: 3 << 20},
			},
		},
	}
	return f
}

// withoutForbidden drops pve4, the node whose storages cannot be read.
func withoutForbidden(f *apitest.Fake) *apitest.Fake {
	f.Nodes = f.Nodes[:3]
	return f
}

func render(t *testing.T, format printer.Format, objs []printer.Object) string {
	t.Helper()
	var out bytes.Buffer
	if err := printer.Print(&out, format, objs, NewHandler().Columns(format == printer.FormatWide)); err != nil {
		t.Fatalf("Print: %v", err)
	}
	return out.String()
}

func normalize(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(lines, "\n")
}

func TestHandlerIsReadOnly(t *testing.T) {
	var h resource.Handler = NewHandler()
	if _, ok := h.(resource.Applier); ok {
		t.Error("Storage implements Applier; it is a read-only kind")
	}
	if _, ok := h.(resource.Deleter); ok {
		t.Error("Storage implements Deleter; it is a read-only kind")
	}
	if _, ok := h.(resource.MultiGetter); !ok {
		t.Error("Storage does not implement MultiGetter; get storage local must show every node's row")
	}
	if got := h.GVK(); got.APIVersion() != "pve.io/v1alpha1" || got.Kind != "Storage" {
		t.Errorf("GVK = %s", got)
	}
	want := "storage,storages,sto"
	if got := strings.Join(h.Aliases(), ","); got != want {
		t.Errorf("Aliases() = %s, want %s", got, want)
	}
}

// One row per (node, storage); a node whose list cannot be read costs
// one row in the table, not the table. The default table reads no
// content.
func TestListTable(t *testing.T) {
	f := seededFake()
	f.Err = map[string]error{"StorageContent": errors.New("must not be called")}
	objs, err := NewHandler().List(context.Background(), f, resource.ReadOptions{Table: true})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	got := render(t, printer.FormatTable, objs)
	want := strings.Join([]string{
		"NAME NODE TYPE CONTENT STATUS USED/TOTAL",
		"local pve1 dir backup,iso,vztmpl active 10.0Gi/100.0Gi",
		"local pve2 dir iso,vztmpl active 5.0Gi/100.0Gi",
		"local-lvm pve1 lvmthin images,rootdir active 1.0Gi/50.0Gi",
		"nfs pve1 nfs iso active 2.0Ti/4.0Ti",
		"nfs pve2 nfs iso inactive -",
		"<offline> pve3 - - - -",
		"<forbidden> pve4 - - - -",
	}, "\n")
	if normalize(got) != want {
		t.Errorf("table =\n%s\nwant\n%s", got, want)
	}
}

// -o name, yaml and json cannot carry a placeholder row: a node that
// refused the read fails them; an offline node is left out.
func TestListNonTable(t *testing.T) {
	_, err := NewHandler().List(context.Background(), seededFake(), resource.ReadOptions{})
	if !errors.Is(err, api.ErrForbidden) || !strings.Contains(err.Error(), "pve4") {
		t.Fatalf("List error = %v, want a forbidden error naming pve4", err)
	}

	objs, err := NewHandler().List(context.Background(), withoutForbidden(seededFake()), resource.ReadOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(objs) != 5 {
		t.Errorf("got %d objects, want the 5 rows of pve1 and pve2", len(objs))
	}
}

func TestListWideCountsVolumes(t *testing.T) {
	objs, err := NewHandler().List(context.Background(), seededFake(), resource.ReadOptions{Detail: true, Table: true})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	got := render(t, printer.FormatWide, objs)
	lines := strings.Split(normalize(got), "\n")
	if lines[0] != "NAME NODE TYPE CONTENT STATUS USED/TOTAL SHARED AVAIL TEMPLATES ISOS" {
		t.Fatalf("header = %s", lines[0])
	}
	want := map[string]string{
		"local pve1":     "no 90.0Gi 1 1",
		"local pve2":     "no 95.0Gi 1 0",
		"local-lvm pve1": "no 49.0Gi - -",
		"nfs pve1":       "yes 2.0Ti - <forbidden>",
		"nfs pve2":       "yes - - <inactive>",
	}
	seen := 0
	for _, line := range lines[1:] {
		f := strings.Fields(line)
		key := f[0] + " " + f[1]
		w, ok := want[key]
		if !ok {
			continue
		}
		seen++
		if strings.Join(f[len(f)-4:], " ") != w {
			t.Errorf("%s ends %q, want %q\n%s", key, strings.Join(f[len(f)-4:], " "), w, got)
		}
	}
	if seen != len(want) {
		t.Errorf("saw %d of the %d rows checked:\n%s", seen, len(want), got)
	}
}

// get storage local shows every node that has a storage named local.
func TestGetAllAcrossNodes(t *testing.T) {
	objs, err := NewHandler().GetAll(context.Background(), seededFake(), "local", resource.ReadOptions{Table: true})
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	got := render(t, printer.FormatTable, objs)
	for _, want := range []string{"local pve1", "local pve2", "<offline> pve3", "<forbidden> pve4"} {
		if !strings.Contains(normalize(got), want) {
			t.Errorf("table lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "local-lvm") || strings.Contains(got, "nfs") {
		t.Errorf("table shows other storages:\n%s", got)
	}
}

// -o yaml lists the vztmpl and iso volids, as osTemplate.volid takes
// them, and nothing else.
func TestYAMLListsVolumes(t *testing.T) {
	objs, err := NewHandler().GetAll(context.Background(), withoutForbidden(seededFake()), "local", resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatalf("GetAll: %v", err)
	}
	out := render(t, printer.FormatYAML, objs)
	for _, want := range []string{
		"kind: Storage", "name: local", "node: pve1", "node: pve2",
		"volid: " + debianTmpl, "volid: " + debianISO, "volid: " + alpineTmpl,
		"content: vztmpl", "content: iso",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("yaml lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "vzdump") {
		t.Errorf("yaml lists a backup:\n%s", out)
	}
	if strings.Contains(out, "spec:") {
		t.Errorf("yaml carries a spec:\n%s", out)
	}
}

func TestGetAllNotFound(t *testing.T) {
	_, err := NewHandler().GetAll(context.Background(), withoutForbidden(seededFake()), "nope", resource.ReadOptions{Table: true})
	if !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("error = %v, want ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "local, local-lvm, nfs") {
		t.Errorf("error %q does not list the storages that exist", err)
	}

	// A node that could not be read may hold it: say so.
	_, err = NewHandler().GetAll(context.Background(), seededFake(), "nope", resource.ReadOptions{Table: true})
	if !errors.Is(err, api.ErrNotFound) || !errors.Is(err, api.ErrForbidden) || !strings.Contains(err.Error(), "pve4") {
		t.Errorf("error = %v, want not found plus the pve4 read failure", err)
	}
}

func TestGetSingle(t *testing.T) {
	h := NewHandler()
	obj, err := h.Get(context.Background(), seededFake(), "local-lvm", resource.ReadOptions{Table: true})
	if err != nil {
		t.Fatalf("Get(local-lvm): %v", err)
	}
	if obj.(*Storage).Status.Node != "pve1" {
		t.Errorf("node = %s", obj.(*Storage).Status.Node)
	}
	if _, err := h.Get(context.Background(), seededFake(), "local", resource.ReadOptions{Table: true}); !errors.Is(err, api.ErrAmbiguousName) {
		t.Errorf("Get(local) error = %v, want ErrAmbiguousName", err)
	}
}

func TestDescribe(t *testing.T) {
	var out bytes.Buffer
	if err := NewHandler().Describe(context.Background(), seededFake(), "local", &out); err != nil {
		t.Fatalf("Describe: %v", err)
	}
	s := out.String()
	for _, want := range []string{
		"Name:", "local", "Kind:", "Storage", "Node:", "pve1", "pve2", "Type:", "dir",
		"Content:", "backup, iso, vztmpl", "Status:", "active",
		"Usage:", "10.0Gi of 100.0Gi (90.0Gi available)",
		"Templates (vztmpl):", debianTmpl, alpineTmpl,
		"ISO images:", debianISO,
		"pve4", "not read", "permission denied",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("describe lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "vzdump") {
		t.Errorf("describe lists a backup:\n%s", s)
	}
}
