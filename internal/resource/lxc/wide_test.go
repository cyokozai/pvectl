package lxc

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/api/apitest"
	"github.com/cyokozai/pvectl/internal/resource"
)

// wideFake holds a running container with two NICs, a running one
// whose interfaces cannot be read but whose address is static, and a
// stopped one.
func wideFake() *apitest.Fake {
	f := &apitest.Fake{}
	f.AddGuest(api.GuestSummary{
		VMID: 130, Name: "ct-web", Node: "pve1", Type: "lxc", Status: "running", Pool: "lab",
		MaxCPU: 2, MaxMem: 1024 << 20, Mem: 200 << 20, CPU: 0.02, Uptime: 600,
		Disk: 1 << 30, MaxDisk: 8 << 30, NetIn: 5 << 20, NetOut: 1 << 20,
	}, map[string]any{
		"hostname": "ct-web", "cores": "2", "memory": "1024", "unprivileged": "1",
		"net0": "name=eth0,bridge=vmbr0,hwaddr=BC:24:11:00:01:01,ip=dhcp,tag=40,firewall=1,type=veth",
		"net1": "name=eth1,bridge=vmbr1,hwaddr=BC:24:11:00:01:02,ip=manual,rate=5,mtu=1400,link_down=1,type=veth",
	})
	f.AddGuest(api.GuestSummary{
		VMID: 131, Name: "ct-quiet", Node: "pve1", Type: "lxc", Status: "running", MaxCPU: 1, MaxMem: 512 << 20,
	}, map[string]any{
		"hostname": "ct-quiet", "cores": "1", "memory": "512",
		"net0": "name=eth0,bridge=vmbr0,hwaddr=BC:24:11:00:01:03,ip=192.0.2.31/24,gw=192.0.2.1,type=veth",
	})
	f.AddGuest(api.GuestSummary{
		VMID: 132, Name: "ct-off", Node: "pve2", Type: "lxc", Status: "stopped", MaxCPU: 1, MaxMem: 256 << 20,
	}, map[string]any{"hostname": "ct-off", "cores": "1", "memory": "256",
		"net0": "name=eth0,bridge=vmbr0,hwaddr=BC:24:11:00:01:04,ip=dhcp,type=veth"})

	f.Interfaces = map[int][]api.GuestInterface{130: {
		{Name: "lo", MAC: "00:00:00:00:00:00", Addresses: []api.IPAddress{{Address: "127.0.0.1", Family: "ipv4", Prefix: 8}}},
		{Name: "eth0", MAC: "bc:24:11:00:01:01", Addresses: []api.IPAddress{
			{Address: "192.0.2.30", Family: "ipv4", Prefix: 24}, {Address: "2001:db8::30", Family: "ipv6", Prefix: 64}}},
	}}
	f.InterfacesErr = map[int]error{131: fmt.Errorf("interfaces: %w", api.ErrForbidden)}
	return f
}

func TestWideColumnNames(t *testing.T) {
	var all, def []string
	for _, c := range NewHandler().Columns(true) {
		all = append(all, c.Name)
		if !c.WideOnly {
			def = append(def, c.Name)
		}
	}
	if got := strings.Join(def, " "); got != "NAME VMID NODE STATUS vCPUS MEMORY" {
		t.Errorf("default columns = %s", got)
	}
	want := "NAME VMID NODE STATUS vCPUS MEMORY UPTIME CPU% MEM-USED DISK NETIN NETOUT HA LOCK POOL TEMPLATE IP MAC BRIDGE VLAN FW TAGS"
	if got := strings.Join(all, " "); got != want {
		t.Errorf("wide columns =\n%s\nwant\n%s", got, want)
	}
}

func TestWideCells(t *testing.T) {
	h := NewHandler()
	objs, err := h.List(context.Background(), wideFake(), resource.ReadOptions{Detail: true})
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
	want := map[string]map[string]string{
		"ct-web": {
			"vCPUS": "2", "CPU%": "2%", "MEM-USED": "200Mi", "DISK": "1.0Gi/8.0Gi", "NETIN": "5Mi", "POOL": "lab",
			"IP": "192.0.2.30 (+1)", "MAC": "BC:24:11:00:01:01,BC:24:11:00:01:02", "BRIDGE": "vmbr0,vmbr1",
			"VLAN": "40,-", "FW": "on,off",
		},
		"ct-quiet": {"IP": "192.0.2.31*"},
		"ct-off":   {"IP": "<stopped>", "CPU%": "-", "TEMPLATE": "-"},
	}
	for name, cells := range want {
		for col, v := range cells {
			if got := rows[name][col]; got != v {
				t.Errorf("%s %s = %q, want %q", name, col, got, v)
			}
		}
	}
	if calls := wideFakeCalls(t); len(calls) != 2 {
		t.Errorf("interfaces asked of %v, want the two running containers only", calls)
	}
}

func wideFakeCalls(t *testing.T) []int {
	t.Helper()
	f := wideFake()
	if _, err := NewHandler().List(context.Background(), f, resource.ReadOptions{Detail: true}); err != nil {
		t.Fatal(err)
	}
	return f.InterfaceCalls()
}

func TestDetailedStatus(t *testing.T) {
	objs, err := NewHandler().List(context.Background(), wideFake(), resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := yaml.Marshal(objs[0])
	for _, want := range []string{
		"vcpus: 2", "memoryUsedBytes: 209715200", "diskBytes: 1073741824", "pool: lab",
		"ipAddresses:\n        - 192.0.2.30\n        - 2001:db8::30", "ipAddressesFrom: guest",
		"- name: net0\n          interface: eth0\n          macAddress: BC:24:11:00:01:01\n          bridge: vmbr0\n          vlan: 40\n          firewall: true",
		"rate: \"5\"", "mtu: 1400", "linkDown: true",
		"- name: eth0\n          macAddress: bc:24:11:00:01:01",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("yaml missing %q:\n%s", want, out)
		}
	}
	quiet, _ := yaml.Marshal(objs[1])
	for _, want := range []string{"ipAddresses:\n        - 192.0.2.31", "ipAddressesFrom: config", "ipAddressesError: 'interfaces: permission denied'"} {
		if !strings.Contains(string(quiet), want) {
			t.Errorf("yaml of ct-quiet missing %q:\n%s", want, quiet)
		}
	}
}

func TestDescribeShowsNetworkDetail(t *testing.T) {
	var sb strings.Builder
	if err := NewHandler().describeNamed(context.Background(), wideFake(), "ct-web", &sb); err != nil {
		t.Fatal(err)
	}
	out := sb.String()
	for _, want := range []string{"net0:", "eth0", "mac=BC:24:11:00:01:01", "vlan=40", "firewall=on", "rate=5MB/s", "link=down",
		"IP Addresses:", "192.0.2.30, 2001:db8::30", "CPU Usage:", "Pool:"} {
		if !strings.Contains(out, want) {
			t.Errorf("describe missing %q:\n%s", want, out)
		}
	}
}

// A container template is marked in the wide table (#80).
func TestWideTemplateColumn(t *testing.T) {
	f := wideFake()
	f.AddGuest(api.GuestSummary{
		VMID: 133, Name: "ct-tpl", Node: "pve1", Type: "lxc", Status: "stopped", MaxCPU: 1, MaxMem: 256 << 20, Template: true,
	}, map[string]any{"hostname": "ct-tpl", "cores": "1", "memory": "256", "template": "1",
		"net0": "name=eth0,bridge=vmbr0,hwaddr=BC:24:11:00:01:05,ip=dhcp,type=veth"})
	h := NewHandler()
	objs, err := h.List(context.Background(), f, resource.ReadOptions{Detail: true})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, o := range objs {
		for _, c := range h.Columns(true) {
			if c.Name == "TEMPLATE" {
				got[o.GetName()] = c.Extract(o)
			}
		}
	}
	if got["ct-tpl"] != "true" || got["ct-web"] != "-" {
		t.Errorf("TEMPLATE cells = %v, want ct-tpl true and ct-web -", got)
	}
}
