package vm

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/printer"
	"github.com/cyokozai/pvectl/internal/resource"
)

// wideFake holds a running VM with an agent and two NICs, a running VM
// whose agent is down but whose cloud-init address is static, and a
// stopped VM.
func wideFake() *apitest.Fake {
	f := &apitest.Fake{}
	f.AddGuest(api.GuestSummary{
		VMID: 120, Name: "web", Node: "pve1", Status: "running", Pool: "lab",
		MaxCPU: 4, MaxMem: 2048 << 20, Mem: 1024 << 20, CPU: 0.13, Uptime: 90000,
		MaxDisk: 32 << 30, NetIn: 3 << 30, NetOut: 512 << 20, HAState: "started",
		Tags: []string{"web"},
	}, map[string]any{
		"name": "web", "cores": "2", "sockets": "2", "memory": "2048", "agent": "1", "tags": "web",
		"net0": "virtio=BC:24:11:00:00:01,bridge=vmbr0,firewall=1,tag=30",
		"net1": "e1000=BC:24:11:00:00:02,bridge=vmbr1,rate=12.5,link_down=1,mtu=9000,queues=4,trunks=10;20",
	})
	f.AddGuest(api.GuestSummary{
		VMID: 121, Name: "quiet", Node: "pve1", Status: "running", MaxCPU: 1, MaxMem: 512 << 20, Lock: "backup",
	}, map[string]any{
		"name": "quiet", "cores": "1", "memory": "512", "agent": "1",
		"net0":      "virtio=BC:24:11:00:00:03,bridge=vmbr0",
		"ipconfig0": "ip=192.0.2.99/24,gw=192.0.2.1",
	})
	f.AddGuest(api.GuestSummary{
		VMID: 122, Name: "off", Node: "pve2", Status: "stopped", MaxCPU: 4, MaxMem: 4096 << 20,
	}, map[string]any{"name": "off", "cores": "4", "memory": "4096", "agent": "1", "net0": "virtio=BC:24:11:00:00:04,bridge=vmbr0"})

	f.Interfaces = map[int][]api.GuestInterface{120: {
		{Name: "lo", MAC: "00:00:00:00:00:00", Addresses: []api.IPAddress{{Address: "127.0.0.1", Family: "ipv4", Prefix: 8}}},
		{Name: "eth0", MAC: "bc:24:11:00:00:01", Addresses: []api.IPAddress{
			{Address: "fe80::1", Family: "ipv6", Prefix: 64},
			{Address: "2001:db8::10", Family: "ipv6", Prefix: 64},
			{Address: "192.0.2.10", Family: "ipv4", Prefix: 24},
		}},
		{Name: "eth1", MAC: "bc:24:11:00:00:02", Addresses: []api.IPAddress{{Address: "198.51.100.10", Family: "ipv4", Prefix: 24}}},
	}}
	f.InterfacesErr = map[int]error{121: fmt.Errorf("agent: %w", api.ErrGuestAgentUnavailable)}
	return f
}

func columnNames(cols []printer.Column, wide bool) string {
	var names []string
	for _, c := range cols {
		if c.WideOnly && !wide {
			continue
		}
		names = append(names, c.Name)
	}
	return strings.Join(names, " ")
}

func TestColumnNames(t *testing.T) {
	cols := NewHandler().Columns(true)
	if got := columnNames(cols, false); got != "NAME VMID NODE STATUS vCPUS MEMORY" {
		t.Errorf("default columns = %s", got)
	}
	want := "NAME VMID NODE STATUS vCPUS MEMORY UPTIME CPU% MEM-USED DISK NETIN NETOUT HA LOCK POOL TEMPLATE IP MODEL MAC BRIDGE VLAN FW TAGS"
	if got := columnNames(cols, true); got != want {
		t.Errorf("wide columns =\n%s\nwant\n%s", got, want)
	}
}

// wideRows renders the detailed list as wide and returns each row's
// cells by column name.
func wideRows(t *testing.T, f *apitest.Fake) map[string]map[string]string {
	t.Helper()
	h := NewHandler()
	objs, err := h.List(context.Background(), f, resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]map[string]string{}
	for _, obj := range objs {
		row := map[string]string{}
		for _, c := range h.Columns(true) {
			row[c.Name] = c.Extract(obj)
		}
		rows[obj.GetName()] = row
	}
	return rows
}

func TestWideCells(t *testing.T) {
	rows := wideRows(t, wideFake())
	want := map[string]map[string]string{
		"web": {
			"vCPUS": "4", "MEMORY": "2048Mi", "UPTIME": "1d1h", "CPU%": "13%", "MEM-USED": "1.0Gi",
			"DISK": "32.0Gi", "NETIN": "3.0Gi", "NETOUT": "512Mi", "HA": "started", "LOCK": "-", "POOL": "lab",
			"IP": "192.0.2.10 (+2)", "MODEL": "virtio,e1000", "MAC": "BC:24:11:00:00:01,BC:24:11:00:00:02",
			"BRIDGE": "vmbr0,vmbr1", "VLAN": "30,-", "FW": "on,off", "TAGS": "web",
		},
		"quiet": {"IP": "192.0.2.99*", "LOCK": "backup", "HA": "-", "POOL": "-", "VLAN": "-", "FW": "off"},
		"off":   {"TEMPLATE": "-", "IP": "<stopped>", "CPU%": "-", "MEM-USED": "-", "NETIN": "-", "NETOUT": "-", "UPTIME": "-"},
	}
	for name, cells := range want {
		for col, v := range cells {
			if got := rows[name][col]; got != v {
				t.Errorf("%s %s = %q, want %q", name, col, got, v)
			}
		}
	}
}

// Without an agent in the config the agent is not asked, and the cell
// says why.
func TestWideNoAgentIsNotAsked(t *testing.T) {
	f := wideFake()
	delete(f.Configs[120], "agent")
	rows := wideRows(t, f)
	if got := rows["web"]["IP"]; got != "<no agent>" {
		t.Errorf("IP = %q, want <no agent>", got)
	}
	for _, vmid := range f.InterfaceCalls() {
		if vmid == 120 || vmid == 122 {
			t.Errorf("asked the agent of vm %d (calls %v)", vmid, f.InterfaceCalls())
		}
	}
}

// A failed config read costs the row its NIC cells, not the command.
func TestWideConfigFailureCostsOnlyTheRow(t *testing.T) {
	f := wideFake()
	f.Err = map[string]error{"QemuConfig": fmt.Errorf("read: %w", api.ErrForbidden)}
	rows := wideRows(t, f)
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	if got := rows["web"]["BRIDGE"]; got != "<forbidden>" {
		t.Errorf("BRIDGE = %q, want <forbidden>", got)
	}
	if got := rows["web"]["IP"]; got != "<forbidden>" {
		t.Errorf("IP = %q, want <forbidden>", got)
	}
}

// The yaml form carries everything the table abbreviates, as structure,
// under status (ADR-006 §8: apply ignores status).
func TestDetailedStatus(t *testing.T) {
	objs, err := NewHandler().List(context.Background(), wideFake(), resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatal(err)
	}
	out, err := yaml.Marshal(objs[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"vcpus: 4", "memoryUsedBytes: 1073741824", "maxDiskBytes: 34359738368", "netInBytes: 3221225472",
		"ha: started", "pool: lab",
		"ipAddresses:\n        - 192.0.2.10\n        - 198.51.100.10\n        - 2001:db8::10",
		"ipAddressesFrom: guest",
		"- name: eth0\n          macAddress: bc:24:11:00:00:01\n          ipAddresses:\n            - fe80::1/64",
		"- name: net0\n          model: virtio\n          macAddress: BC:24:11:00:00:01\n          bridge: vmbr0\n          vlan: 30\n          firewall: true",
		"rate: \"12.5\"", "linkDown: true", "mtu: 9000", "queues: 4", "trunks: 10;20",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("yaml missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(string(out), "127.0.0.1") {
		t.Errorf("yaml carries the loopback address:\n%s", out)
	}

	quiet, _ := yaml.Marshal(objs[1])
	for _, want := range []string{"ipAddresses:\n        - 192.0.2.99", "ipAddressesFrom: config", "ipAddressesError: ", "lock: backup"} {
		if !strings.Contains(string(quiet), want) {
			t.Errorf("yaml of quiet missing %q:\n%s", want, quiet)
		}
	}
	off, _ := yaml.Marshal(objs[2])
	if !strings.Contains(string(off), "ipAddressesError: guest is not running") || strings.Contains(string(off), "ipAddresses:") {
		t.Errorf("yaml of off:\n%s", off)
	}
}

func TestDescribeShowsNetworkDetail(t *testing.T) {
	var sb strings.Builder
	if err := NewHandler().describeNamed(context.Background(), wideFake(), "web", &sb); err != nil {
		t.Fatal(err)
	}
	out := sb.String()
	for _, want := range []string{
		"net0:", "virtio", "mac=BC:24:11:00:00:01", "bridge=vmbr0", "vlan=30", "firewall=on",
		"net1:", "rate=12.5MB/s", "link=down", "mtu=9000",
		"IP Addresses:", "192.0.2.10", "2001:db8::10",
		"eth0", "fe80::1/64",
		"CPU Usage:", "13%", "Memory Used:", "HA:", "started", "Pool:", "lab",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("describe missing %q:\n%s", want, out)
		}
	}

	sb.Reset()
	if err := NewHandler().describeNamed(context.Background(), wideFake(), "quiet", &sb); err != nil {
		t.Fatal(err)
	}
	if out := sb.String(); !strings.Contains(out, "qemu guest agent unavailable") || !strings.Contains(out, "192.0.2.99 (from the config") {
		t.Errorf("describe of quiet lacks the reason or the fallback:\n%s", out)
	}
}

// A template is a stopped VM that clone reads from; the wide table
// marks it and status carries template: true (#80).
func TestWideTemplateColumn(t *testing.T) {
	f := wideFake()
	f.AddGuest(api.GuestSummary{
		VMID: 123, Name: "tpl", Node: "pve1", Status: "stopped", MaxCPU: 1, MaxMem: 512 << 20, Template: true,
	}, map[string]any{"name": "tpl", "cores": "1", "memory": "512", "template": "1"})
	rows := wideRows(t, f)
	if got := rows["tpl"]["TEMPLATE"]; got != "true" {
		t.Errorf("tpl TEMPLATE = %q, want true", got)
	}
	if got := rows["web"]["TEMPLATE"]; got != "-" {
		t.Errorf("web TEMPLATE = %q, want -", got)
	}
	objs, err := NewHandler().List(context.Background(), f, resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objs {
		out, _ := yaml.Marshal(o)
		has := strings.Contains(string(out), "template: true")
		if want := o.GetName() == "tpl"; has != want {
			t.Errorf("%s: yaml has template: true = %v, want %v\n%s", o.GetName(), has, want, out)
		}
	}
}
