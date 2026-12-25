package node

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/printer"
	"github.com/cyokozai/pvectl/internal/resource"
)

func seededFake() *apitest.Fake {
	return &apitest.Fake{
		Nodes: []api.NodeSummary{
			{Name: "pve2", Status: "offline"},
			{Name: "pve1", Status: "online", CPU: new(0.125), MaxCPU: new(8), Mem: new(uint64(3 << 30)), MaxMem: new(uint64(32 << 30)), Uptime: new(int64(90061))},
			{Name: "pve3", Status: "online", CPU: new(0.5), MaxCPU: new(4), Mem: new(uint64(1 << 30)), MaxMem: new(uint64(8 << 30)), Uptime: new(int64(59))},
		},
		NodeNetworks: map[string][]api.NodeInterface{
			"pve1": {
				{Name: "vmbr0", Type: "bridge", CIDR: "192.0.2.5/24", Active: true},
				{Name: "vmbr1", Type: "OVSBridge", Active: true},
			},
		},
		NodeNetworkErr: map[string]error{
			// Never asked: an offline node is not read.
			"pve2": errors.New("no route to host"),
			"pve3": fmt.Errorf("%w: reading network of node pve3", api.ErrForbidden),
		},
	}
}

// render prints objs as the get command would.
func render(t *testing.T, format printer.Format, objs []printer.Object) string {
	t.Helper()
	var out bytes.Buffer
	if err := printer.Print(&out, format, objs, NewHandler().Columns(format == printer.FormatWide)); err != nil {
		t.Fatalf("Print: %v", err)
	}
	return out.String()
}

func TestHandlerIsReadOnly(t *testing.T) {
	var h resource.Handler = NewHandler()
	if _, ok := h.(resource.Applier); ok {
		t.Error("Node implements Applier; it is a read-only kind (ADR-006 §5)")
	}
	if _, ok := h.(resource.Deleter); ok {
		t.Error("Node implements Deleter; it is a read-only kind (ADR-006 §5)")
	}
	if got := h.GVK(); got.APIVersion() != "pve.io/v1alpha1" || got.Kind != "Node" {
		t.Errorf("GVK = %s", got)
	}
	want := []string{"node", "nodes", "no"}
	if got := h.Aliases(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("Aliases() = %v, want %v", got, want)
	}
}

// The default table is one API call: GET /nodes, no per-node read.
func TestListTableReadsNodesOnly(t *testing.T) {
	f := seededFake()
	f.Err = map[string]error{"NodeNetwork": errors.New("must not be called")}
	objs, err := NewHandler().List(context.Background(), f, resource.ReadOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	got := render(t, printer.FormatTable, objs)
	want := strings.Join([]string{
		"NAME   STATUS    CORES   CPU%   MEMORY        UPTIME",
		"pve1   online    8       12%    3.0Gi/32.0Gi   1d1h",
		"pve2   offline   -       -      -             -",
		"pve3   online    4       50%    1.0Gi/8.0Gi   59s",
	}, "\n") + "\n"
	if normalize(got) != normalize(want) {
		t.Errorf("table =\n%s\nwant\n%s", got, want)
	}
}

// -o wide adds BRIDGES, read per online node; a node that cannot be read
// costs its own cell, not the table (#97, PR #100).
func TestListWideBridges(t *testing.T) {
	objs, err := NewHandler().List(context.Background(), seededFake(), resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	got := render(t, printer.FormatWide, objs)
	cells := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(got), "\n")[1:] {
		fields := strings.Fields(line)
		cells[fields[0]] = fields[len(fields)-1]
	}
	want := map[string]string{"pve1": "vmbr0,vmbr1", "pve2": "<offline>", "pve3": "<forbidden>"}
	for name, cell := range want {
		if cells[name] != cell {
			t.Errorf("BRIDGES of %s = %q, want %q\n%s", name, cells[name], cell, got)
		}
	}
	if !strings.Contains(strings.SplitN(got, "\n", 2)[0], "BRIDGES") {
		t.Errorf("wide header has no BRIDGES:\n%s", got)
	}
}

func TestBridgesCellOtherError(t *testing.T) {
	f := seededFake()
	f.NodeNetworkErr["pve1"] = errors.New("500 boom")
	objs, err := NewHandler().List(context.Background(), f, resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if got := objs[0].(*Node).bridgesCell(); got != "<error>" {
		t.Errorf("bridgesCell = %q, want <error>", got)
	}
}

func TestBridgesCellNone(t *testing.T) {
	f := seededFake()
	f.NodeNetworks["pve1"] = nil
	obj, err := NewHandler().Get(context.Background(), f, "pve1", resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got := obj.(*Node).bridgesCell(); got != "<none>" {
		t.Errorf("bridgesCell = %q, want <none>", got)
	}
}

func TestGetNotFound(t *testing.T) {
	_, err := NewHandler().Get(context.Background(), seededFake(), "nope", resource.ReadOptions{})
	if !errors.Is(err, api.ErrNotFound) {
		t.Fatalf("Get error = %v, want ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "pve1, pve2, pve3") {
		t.Errorf("error %q does not list the nodes that exist", err)
	}
}

// -o yaml has no spec: a node is not declared (ADR-005, ADR-006 §5).
// status carries the state and the bridges with their addresses.
func TestYAMLHasStatusOnly(t *testing.T) {
	obj, err := NewHandler().Get(context.Background(), seededFake(), "pve1", resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	out := render(t, printer.FormatYAML, []printer.Object{obj})
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("yaml: %v\n%s", err, out)
	}
	if _, has := doc["spec"]; has {
		t.Errorf("yaml has spec:\n%s", out)
	}
	if doc["apiVersion"] != "pve.io/v1alpha1" || doc["kind"] != "Node" {
		t.Errorf("type meta wrong:\n%s", out)
	}
	for _, want := range []string{"state: online", "cores: 8", "name: vmbr0", "cidr: 192.0.2.5/24", "type: OVSBridge"} {
		if !strings.Contains(out, want) {
			t.Errorf("yaml lacks %q:\n%s", want, out)
		}
	}
}

func TestYAMLCarriesBridgesError(t *testing.T) {
	obj, err := NewHandler().Get(context.Background(), seededFake(), "pve3", resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	out := render(t, printer.FormatYAML, []printer.Object{obj})
	if !strings.Contains(out, "bridgesError:") || !strings.Contains(out, "permission denied") {
		t.Errorf("yaml lacks bridgesError:\n%s", out)
	}
}

func TestDescribe(t *testing.T) {
	var out bytes.Buffer
	if err := NewHandler().Describe(context.Background(), seededFake(), "pve1", &out); err != nil {
		t.Fatalf("Describe: %v", err)
	}
	for _, want := range []string{
		"Name:", "pve1", "Kind:", "Node", "Status:", "online",
		"CPU:", "12% of 8 cores", "Memory:", "3.0Gi of 32.0Gi", "Uptime:", "1d1h",
		"Bridges:", "vmbr0", "bridge 192.0.2.5/24", "vmbr1", "OVSBridge",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("describe lacks %q:\n%s", want, out.String())
		}
	}
}

func TestDescribeShowsBridgesReason(t *testing.T) {
	var out bytes.Buffer
	if err := NewHandler().Describe(context.Background(), seededFake(), "pve3", &out); err != nil {
		t.Fatalf("Describe: %v", err)
	}
	if !strings.Contains(out.String(), "not read") || !strings.Contains(out.String(), "permission denied") {
		t.Errorf("describe does not say why the bridges are missing:\n%s", out.String())
	}
}

// normalize collapses runs of spaces so the test does not depend on
// tabwriter's padding.
func normalize(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.Join(lines, "\n")
}
