package e2e

import (
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

// tableCells maps each data row's NAME to its cells by column. Columns
// are found by header position, which tabwriter keeps aligned.
func tableCells(t *testing.T, out string) map[string]map[string]string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	header := lines[0]
	var names []string
	var starts []int
	for i := 0; i < len(header); {
		if header[i] == ' ' {
			i++
			continue
		}
		j := i
		for j < len(header) && header[j] != ' ' {
			j++
		}
		names, starts = append(names, header[i:j]), append(starts, i)
		i = j
	}
	rows := map[string]map[string]string{}
	for _, line := range lines[1:] {
		row := map[string]string{}
		for k, name := range names {
			end := len(line)
			if k+1 < len(starts) && starts[k+1] < end {
				end = starts[k+1]
			}
			if starts[k] < len(line) {
				row[name] = strings.TrimSpace(line[starts[k]:end])
			}
		}
		rows[row["NAME"]] = row
	}
	return rows
}

func widest(out string) int {
	n := 0
	for _, line := range strings.Split(out, "\n") {
		n = max(n, len(line))
	}
	return n
}

func TestGetVMWideOutput(t *testing.T) {
	e := newEnv(t)
	seedWideGuests(e)
	stdout, stderr, err := e.run(t, "get", "vm", "-o", "wide")
	if err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	t.Logf("get vm -o wide (%d columns wide):\n%s", widest(stdout), stdout)

	header := strings.Fields(strings.SplitN(stdout, "\n", 2)[0])
	want := "NAME VMID NODE STATUS vCPUS MEMORY UPTIME CPU% MEM-USED DISK NETIN NETOUT HA LOCK POOL TEMPLATE IP MODEL MAC BRIDGE VLAN FW TAGS"
	if got := strings.Join(header, " "); got != want {
		t.Fatalf("header = %s", got)
	}
	rows := tableCells(t, stdout)
	checks := map[string]map[string]string{
		"web": {
			"vCPUS": "4", "CPU%": "12%", "MEM-USED": "1.0Gi", "DISK": "32.0Gi", "NETIN": "3.0Gi", "NETOUT": "512Mi",
			"HA": "started", "IP": "192.0.2.10 (+2)", "MODEL": "virtio,e1000",
			"MAC": "BC:24:11:00:00:01,BC:24:11:00:00:02", "BRIDGE": "vmbr0,vmbr1", "VLAN": "30,-", "FW": "on,off",
		},
		"noagent":         {"IP": "<no agent>", "LOCK": "backup", "FW": "off"},
		"off":             {"IP": "<stopped>", "POOL": "lab", "CPU%": "-", "TEMPLATE": "-"},
		"template-ubuntu": {"IP": "<stopped>", "MODEL": "-", "TEMPLATE": "true"},
	}
	for name, cells := range checks {
		for col, v := range cells {
			if got := rows[name][col]; got != v {
				t.Errorf("%s %s = %q, want %q", name, col, got, v)
			}
		}
	}

	// The default table keeps its six columns and the new name.
	stdout, _, err = e.run(t, "get", "vm")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(strings.SplitN(stdout, "\n", 2)[0]), " "); got != "NAME VMID NODE STATUS vCPUS MEMORY" {
		t.Fatalf("default header = %s", got)
	}
	t.Logf("get vm (%d columns wide):\n%s", widest(stdout), stdout)
}

func TestGetVMWideAgentFailures(t *testing.T) {
	e := newEnv(t)
	for i, state := range []pvefake.AgentState{pvefake.AgentNotRunning, pvefake.AgentForbidden} {
		name := []string{"agentdown", "denied"}[i]
		e.server.AddGuest(pvefake.Guest{
			VMID: 140 + i, Name: name, Node: "pve1", Status: "running",
			Config: map[string]any{"name": name, "cores": "1", "memory": "512", "agent": "1", "net0": "virtio=BC:24:11:00:00:09,bridge=vmbr0"},
			Agent:  state,
		})
	}
	stdout, stderr, err := e.run(t, "get", "vm", "-o", "wide")
	if err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	rows := tableCells(t, stdout)
	if got := rows["agentdown"]["IP"]; got != "<agent not running>" {
		t.Errorf("agentdown IP = %q\n%s", got, stdout)
	}
	if got := rows["denied"]["IP"]; got != "<forbidden>" {
		t.Errorf("denied IP = %q\n%s", got, stdout)
	}

	// describe carries the full reason, and -v logs it.
	stdout, stderr, err = e.run(t, "describe", "vm", "agentdown", "-v", "2")
	if err != nil {
		t.Fatalf("describe: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(stdout, "<agent not running>") || !strings.Contains(stdout, "QEMU guest agent is not running") {
		t.Errorf("describe lacks the reason:\n%s", stdout)
	}
	if !strings.Contains(stderr, "no addresses from the guest agent") {
		t.Errorf("-v 2 lacks the reason:\n%s", stderr)
	}
}

func TestGetLxcWideOutput(t *testing.T) {
	e := newEnv(t)
	e.server.AddGuest(pvefake.Guest{
		VMID: 130, Name: "ct-on", Node: "pve1", Type: "lxc", Status: "running",
		Config: map[string]any{"hostname": "ct-on", "cores": "2", "memory": "512",
			"net0": "name=eth0,bridge=vmbr0,hwaddr=BC:24:11:00:01:01,ip=dhcp,tag=40,firewall=1,type=veth",
			"net1": "name=eth1,bridge=vmbr1,hwaddr=BC:24:11:00:01:05,ip=manual,type=veth"},
		Usage: pvefake.Usage{CPU: 0.03, Mem: 100 << 20, Disk: 700 << 20, MaxDisk: 8 << 30, NetIn: 20 << 20, NetOut: 2 << 20},
		Interfaces: []pvefake.Interface{
			{Name: "lo", MAC: "00:00:00:00:00:00", IPs: []string{"127.0.0.1/8"}},
			{Name: "eth0", MAC: "bc:24:11:00:01:01", IPs: []string{"192.0.2.30/24", "2001:db8::30/64"}},
		},
	})
	e.server.AddGuest(pvefake.Guest{
		VMID: 131, Name: "ct-off", Node: "pve1", Type: "lxc", Status: "stopped",
		Config: map[string]any{"hostname": "ct-off", "cores": "1", "memory": "256",
			"net0": "name=eth0,bridge=vmbr1,hwaddr=BC:24:11:00:01:02,ip=192.0.2.31/24,type=veth"},
		Usage: pvefake.Usage{MaxDisk: 4 << 30},
	})
	stdout, stderr, err := e.run(t, "get", "linuxcontainer", "-o", "wide")
	if err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	t.Logf("get linuxcontainer -o wide (%d columns wide):\n%s", widest(stdout), stdout)
	rows := tableCells(t, stdout)
	want := map[string]map[string]string{
		"ct-on":  {"vCPUS": "2", "IP": "192.0.2.30 (+1)", "MAC": "BC:24:11:00:01:01,BC:24:11:00:01:05", "BRIDGE": "vmbr0,vmbr1", "VLAN": "40,-", "FW": "on,off", "DISK": "700Mi/8.0Gi"},
		"ct-off": {"IP": "<stopped>", "MAC": "BC:24:11:00:01:02"},
	}
	for name, cells := range want {
		for col, v := range cells {
			if got := rows[name][col]; got != v {
				t.Errorf("%s %s = %q, want %q", name, col, got, v)
			}
		}
	}
}

// The yaml carries the observed status in full, and applying it back
// changes nothing: apply ignores status (ADR-006 §8).
func TestGetYAMLWithStatusRoundTrips(t *testing.T) {
	e := newEnv(t)
	if _, stderr, err := e.run(t, "apply", "-f", writeManifest(t, 2, 1024)); err != nil {
		t.Fatalf("apply: %v\nstderr: %s", err, stderr)
	}
	g := e.server.Guest(200)
	g.Status = "running"
	g.Config["agent"] = "1"
	g.Usage = pvefake.Usage{CPU: 0.05, Mem: 300 << 20, MaxDisk: 16 << 30, NetIn: 1 << 20, NetOut: 2 << 20}
	g.Interfaces = []pvefake.Interface{{Name: "eth0", MAC: "bc:24:11:00:00:20", IPs: []string{"192.0.2.20/24"}}}
	e.server.AddGuest(*g)

	exported, stderr, err := e.run(t, "get", "vm", "e2e-vm", "-o", "yaml")
	if err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	t.Logf("get vm e2e-vm -o yaml:\n%s", exported)
	for _, want := range []string{"status:", "ipAddresses:", "- 192.0.2.20", "ipAddressesFrom: guest", "networks:", "macAddress:", "memoryUsedBytes:"} {
		if !strings.Contains(exported, want) {
			t.Errorf("yaml lacks %q", want)
		}
	}
	stdout, stderr, err := e.run(t, "apply", "-f", writeFile(t, "export.yaml", exported))
	if err != nil || !strings.Contains(stdout, "virtualmachine/e2e-vm unchanged") {
		t.Fatalf("apply(export) = %q, %v\nstderr: %s", stdout, err, stderr)
	}

	list, stderr, err := e.run(t, "get", "vm", "-o", "yaml")
	if err != nil {
		t.Fatalf("get list: %v\nstderr: %s", err, stderr)
	}
	head := list
	if len(head) > 1500 {
		head = head[:1500]
	}
	t.Logf("get vm -o yaml (head):\n%s", head)
	stdout, stderr, err = e.run(t, "apply", "-f", writeFile(t, "all.yaml", list))
	if err != nil || strings.Count(stdout, " unchanged") != 2 {
		t.Fatalf("apply(list export) = %q, %v\nstderr: %s", stdout, err, stderr)
	}
}

func TestGetLxcYAMLWithStatusRoundTrips(t *testing.T) {
	e := newEnv(t)
	if _, stderr, err := e.run(t, "apply", "-f", writeFile(t, "ct.yaml", ctManifest)); err != nil {
		t.Fatalf("apply: %v\nstderr: %s", err, stderr)
	}
	var vmid int
	for id := 100; id < 400; id++ {
		if g := e.server.Guest(id); g != nil && g.Type == "lxc" {
			vmid = id
		}
	}
	g := e.server.Guest(vmid)
	g.Status = "running"
	g.Interfaces = []pvefake.Interface{{Name: "eth0", MAC: "bc:24:11:00:00:30", IPs: []string{"192.0.2.40/24"}}}
	e.server.AddGuest(*g)

	exported, stderr, err := e.run(t, "get", "ct", g.Name, "-o", "yaml")
	if err != nil {
		t.Fatalf("get: %v\nstderr: %s", err, stderr)
	}
	if !strings.Contains(exported, "- 192.0.2.40") || !strings.Contains(exported, "macAddress:") {
		t.Errorf("yaml lacks the observed network:\n%s", exported)
	}
	stdout, stderr, err := e.run(t, "apply", "-f", writeFile(t, "export.yaml", exported))
	if err != nil || !strings.Contains(stdout, " unchanged") {
		t.Fatalf("apply(export) = %q, %v\nstderr: %s\nexport:\n%s", stdout, err, stderr, exported)
	}
}
