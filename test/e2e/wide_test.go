package e2e

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// countRequests counts how often the fake saw "METHOD path".
func countRequests(s *pvefake.Server, request string) int {
	n := 0
	for _, r := range s.Requests() {
		if r == request {
			n++
		}
	}
	return n
}

// countMatching counts requests that start with prefix and end with suffix.
func countMatching(s *pvefake.Server, prefix, suffix string) int {
	n := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, prefix) && strings.HasSuffix(r, suffix) {
			n++
		}
	}
	return n
}

const clusterList = "GET /api2/json/cluster/resources"

// `get vm A B C` resolves three names against one cluster list (#95).
func TestGetSeveralNamesReadsTheClusterListOnce(t *testing.T) {
	e := newEnv(t)
	for i, name := range []string{"a", "b"} {
		e.server.AddGuest(pvefake.Guest{
			VMID: 110 + i, Name: name, Node: "pve1",
			Config: map[string]any{"name": name, "cores": "1", "memory": "512"},
		})
	}

	stdout, stderr, err := e.run(t, "get", "vm", "a", "b", "template-ubuntu")
	if err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	for _, name := range []string{"a", "b", "template-ubuntu"} {
		if !strings.Contains(stdout, name) {
			t.Fatalf("stdout lacks %q:\n%s", name, stdout)
		}
	}
	if got := countRequests(e.server, clusterList); got != 1 {
		t.Fatalf("cluster list read %d times, want 1; requests: %v", got, e.server.Requests())
	}
}

// seedWideGuests adds the VMs the wide tests read: one whose agent
// answers, one without an agent, one stopped, next to the env's
// stopped template (vmid 100).
func seedWideGuests(e *env) {
	e.server.AddGuest(pvefake.Guest{
		VMID: 120, Name: "web", Node: "pve1", Status: "running",
		Config: map[string]any{
			"name": "web", "cores": "2", "sockets": "2", "memory": "2048", "agent": "1",
			"net0":      "virtio=BC:24:11:00:00:01,bridge=vmbr0,firewall=1,tag=30",
			"net1":      "e1000=BC:24:11:00:00:02,bridge=vmbr1,rate=12.5",
			"ipconfig0": "ip=192.0.2.99/24,gw=192.0.2.1",
		},
		Usage: pvefake.Usage{CPU: 0.125, Mem: 1024 << 20, MaxDisk: 32 << 30, NetIn: 3 << 30, NetOut: 512 << 20, HAState: "started"},
		Interfaces: []pvefake.Interface{
			{Name: "lo", MAC: "00:00:00:00:00:00", IPs: []string{"127.0.0.1/8", "::1/128"}},
			{Name: "eth0", MAC: "bc:24:11:00:00:01", IPs: []string{"fe80::1/64", "2001:db8::10/64", "192.0.2.10/24"}},
			{Name: "eth1", MAC: "bc:24:11:00:00:02", IPs: []string{"198.51.100.10/24"}},
		},
	})
	e.server.AddGuest(pvefake.Guest{
		VMID: 121, Name: "noagent", Node: "pve1", Status: "running",
		Config: map[string]any{"name": "noagent", "cores": "1", "memory": "512", "net0": "virtio=BC:24:11:00:00:03,bridge=vmbr0"},
		Usage:  pvefake.Usage{CPU: 0.01, Mem: 256 << 20, MaxDisk: 8 << 30, Lock: "backup"},
	})
	e.server.AddGuest(pvefake.Guest{
		VMID: 122, Name: "off", Node: "pve2", Status: "stopped", Pool: "lab",
		Config: map[string]any{"name": "off", "cores": "4", "memory": "4096", "agent": "1", "net0": "virtio=BC:24:11:00:00:04,bridge=vmbr0,link_down=1"},
		Usage:  pvefake.Usage{MaxDisk: 16 << 30},
	})
}

// The default table and -o name read the cluster list and each online
// node's list, never one guest at a time (#95, #141);
// -o wide/yaml/json read each VM's config, and ask the agent only of
// the VM that runs with an agent enabled (#96, #97, #98).
func TestGetVMReadsPerGuestOnlyWhenAsked(t *testing.T) {
	for _, format := range []string{"", "name"} {
		t.Run("format "+format, func(t *testing.T) {
			e := newEnv(t)
			seedWideGuests(e)
			e.server.AddNode("pve1", "online")
			e.server.AddNode("pve2", "online")
			e.server.AddNode("pve3", "offline")
			args := []string{"get", "vm"}
			if format != "" {
				args = append(args, "-o", format)
			}
			if _, stderr, err := e.run(t, args...); err != nil {
				t.Fatalf("get: %v\nstderr: %s", err, stderr)
			}
			got := e.server.Requests()
			slices.Sort(got)
			want := []string{clusterList, "GET /api2/json/nodes", "GET /api2/json/nodes/pve1/qemu", "GET /api2/json/nodes/pve2/qemu"}
			if !slices.Equal(got, want) {
				t.Fatalf("requests = %v, want %v", got, want)
			}
		})
	}

	for _, format := range []string{"wide", "yaml", "json"} {
		t.Run("format "+format, func(t *testing.T) {
			e := newEnv(t)
			seedWideGuests(e)
			if _, stderr, err := e.run(t, "get", "vm", "-o", format); err != nil {
				t.Fatalf("get: %v\nstderr: %s", err, stderr)
			}
			if got := countRequests(e.server, clusterList); got != 1 {
				t.Errorf("cluster list read %d times, want 1", got)
			}
			if got := countMatching(e.server, "GET /api2/json/nodes/", "/config"); got != 4 {
				t.Errorf("config read %d times, want 4 (one per VM)", got)
			}
			if got := countMatching(e.server, "GET /api2/json/nodes/", "/agent/network-get-interfaces"); got != 1 {
				t.Errorf("agent asked %d times, want 1 (only the running VM with an agent): %v", got, e.server.Requests())
			}
			if !e.server.SawRequest("GET", "/api2/json/nodes/pve1/qemu/120/agent/network-get-interfaces") {
				t.Errorf("agent of vm 120 not asked: %v", e.server.Requests())
			}
		})
	}
}

// One VM whose agent never answers costs its own row the agent
// deadline; the command still finishes, with every row in VMID order
// (#96, #98).
func TestGetVMWideSurvivesAStalledAgent(t *testing.T) {
	e := newEnv(t)
	seedWideGuests(e)
	e.server.AddGuest(pvefake.Guest{
		VMID: 119, Name: "stuck", Node: "pve1", Status: "running",
		Config:     map[string]any{"name": "stuck", "cores": "1", "memory": "512", "agent": "1"},
		AgentDelay: time.Minute,
	})

	start := time.Now()
	stdout, stderr, err := e.run(t, "get", "vm", "-o", "wide")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	if elapsed > 9*time.Second {
		t.Fatalf("took %s, want the 6s agent deadline plus a little", elapsed)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	var names []string
	for _, line := range lines[1:] {
		names = append(names, strings.Fields(line)[0])
	}
	if got := strings.Join(names, " "); got != "template-ubuntu stuck web noagent off" {
		t.Fatalf("rows = %q, want VMID order\n%s", got, stdout)
	}
	t.Logf("elapsed %s\n%s", elapsed, stdout)
}

// Containers need no agent: the wide read asks /interfaces of the
// running container only.
func TestGetLxcWideReadsInterfacesOfRunningContainers(t *testing.T) {
	e := newEnv(t)
	e.server.AddGuest(pvefake.Guest{
		VMID: 130, Name: "ct-on", Node: "pve1", Type: "lxc", Status: "running",
		Config: map[string]any{"hostname": "ct-on", "cores": "1", "memory": "512",
			"net0": "name=eth0,bridge=vmbr0,hwaddr=BC:24:11:00:01:01,ip=dhcp,tag=40,firewall=1,type=veth"},
		Interfaces: []pvefake.Interface{
			{Name: "lo", MAC: "00:00:00:00:00:00", IPs: []string{"127.0.0.1/8"}},
			{Name: "eth0", MAC: "bc:24:11:00:01:01", IPs: []string{"192.0.2.30/24", "2001:db8::30/64"}},
		},
	})
	e.server.AddGuest(pvefake.Guest{
		VMID: 131, Name: "ct-off", Node: "pve1", Type: "lxc", Status: "stopped",
		Config: map[string]any{"hostname": "ct-off", "cores": "1", "memory": "256",
			"net0": "name=eth0,bridge=vmbr1,hwaddr=BC:24:11:00:01:02,ip=192.0.2.31/24,type=veth"},
	})

	if _, stderr, err := e.run(t, "get", "ct"); err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	if reqs := e.server.Requests(); len(reqs) != 2 {
		t.Fatalf("default table made %v, want only the cluster and node lists", reqs)
	}

	e2 := newEnv(t)
	e2.server.AddGuest(*e.server.Guest(130))
	e2.server.AddGuest(*e.server.Guest(131))
	if _, stderr, err := e2.run(t, "get", "ct", "-o", "wide"); err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	if got := countMatching(e2.server, "GET /api2/json/nodes/", "/interfaces"); got != 1 ||
		!e2.server.SawRequest("GET", "/api2/json/nodes/pve1/lxc/130/interfaces") {
		t.Fatalf("interfaces requests wrong: %v", e2.server.Requests())
	}
}
