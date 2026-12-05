package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cyokozai/pvectl/internal/config"
	"github.com/cyokozai/pvectl/test/pvefake"
)

const agentRequest = "GET /api2/json/nodes/pve1/qemu/120/agent/network-get-interfaces"

// newAgentClient connects with a short agent deadline, so the tests
// that make the agent stall finish quickly.
func newAgentClient(t *testing.T, s *pvefake.Server, agentTimeout time.Duration) Client {
	t.Helper()
	c, err := New(context.Background(),
		config.Node{Server: s.URL()},
		config.User{Token: testToken},
		Options{TaskTimeout: 10 * time.Second, AgentTimeout: agentTimeout},
	)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return c
}

func agentVM(mod func(g *pvefake.Guest)) pvefake.Guest {
	g := pvefake.Guest{
		VMID: 120, Name: "agent-vm", Node: "pve1", Status: "running",
		Config: map[string]any{"name": "agent-vm", "agent": "1"},
		Interfaces: []pvefake.Interface{
			{Name: "lo", MAC: "00:00:00:00:00:00", IPs: []string{"127.0.0.1/8", "::1/128"}},
			{Name: "eth0", MAC: "bc:24:11:00:00:01", IPs: []string{"2001:db8::10/64", "192.0.2.10/24"}},
		},
	}
	if mod != nil {
		mod(&g)
	}
	return g
}

var vm120 = &GuestRef{VMID: 120, Node: "pve1", Type: "qemu"}

// The cluster list already carries the observed load; it used to be
// dropped here (#97).
func TestListGuestsCarriesUsage(t *testing.T) {
	s := newTestServer(t)
	s.AddGuest(agentVM(func(g *pvefake.Guest) {
		g.Pool = "lab"
		g.Config["template"] = "1"
		g.Usage = pvefake.Usage{CPU: 0.25, Mem: 300 << 20, Disk: 1 << 30, MaxDisk: 8 << 30,
			NetIn: 1000, NetOut: 2000, DiskRead: 3000, DiskWrite: 4000, HAState: "started", Lock: "backup"}
	}))
	guests, err := newTestClient(t, s).ListGuests(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got *GuestSummary
	for i := range guests {
		if guests[i].VMID == 120 {
			got = &guests[i]
		}
	}
	want := GuestSummary{
		VMID: 120, Name: "agent-vm", Node: "pve1", Type: "qemu", Status: "running", Pool: "lab",
		CPU: 0.25, MaxCPU: 1, Mem: 300 << 20, Uptime: 3600,
		Disk: 1 << 30, MaxDisk: 8 << 30, NetIn: 1000, NetOut: 2000, DiskRead: 3000, DiskWrite: 4000,
		HAState: "started", Lock: "backup", Template: true,
	}
	if got == nil || got.HAState != want.HAState || got.Lock != want.Lock || !got.Template ||
		got.Disk != want.Disk || got.MaxDisk != want.MaxDisk || got.NetIn != want.NetIn || got.NetOut != want.NetOut ||
		got.DiskRead != want.DiskRead || got.DiskWrite != want.DiskWrite || got.Mem != want.Mem || got.Pool != want.Pool {
		t.Fatalf("summary = %+v\nwant      %+v", got, want)
	}
}

func TestGuestInterfacesFromAgent(t *testing.T) {
	s := newTestServer(t)
	s.AddGuest(agentVM(nil))
	c := newTestClient(t, s)

	ifs, err := c.GuestInterfaces(context.Background(), vm120)
	if err != nil {
		t.Fatalf("GuestInterfaces() error = %v", err)
	}
	if len(ifs) != 2 || ifs[1].Name != "eth0" || ifs[1].MAC != "bc:24:11:00:00:01" {
		t.Fatalf("interfaces = %+v", ifs)
	}
	want := []IPAddress{{Address: "2001:db8::10", Family: "ipv6", Prefix: 64}, {Address: "192.0.2.10", Family: "ipv4", Prefix: 24}}
	if got := ifs[1].Addresses; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("eth0 addresses = %+v, want %+v", got, want)
	}
}

func TestGuestInterfacesFromLxc(t *testing.T) {
	s := newTestServer(t)
	s.AddGuest(pvefake.Guest{
		VMID: 130, Name: "ct", Node: "pve1", Type: "lxc", Status: "running",
		Interfaces: []pvefake.Interface{{Name: "eth0", MAC: "bc:24:11:00:00:02", IPs: []string{"192.0.2.20/24", "2001:db8::20/64"}}},
	})
	c := newTestClient(t, s)

	ifs, err := c.GuestInterfaces(context.Background(), &GuestRef{VMID: 130, Node: "pve1", Type: "lxc"})
	if err != nil {
		t.Fatalf("GuestInterfaces() error = %v", err)
	}
	if len(ifs) != 1 || ifs[0].MAC != "bc:24:11:00:00:02" || len(ifs[0].Addresses) != 2 ||
		ifs[0].Addresses[0].Address != "192.0.2.20" || ifs[0].Addresses[1].Family != "ipv6" {
		t.Fatalf("interfaces = %+v", ifs)
	}
	if !s.SawRequest("GET", "/api2/json/nodes/pve1/lxc/130/interfaces") {
		t.Fatalf("lxc interfaces endpoint not reached: %v", s.Requests())
	}
}

// Each way Proxmox VE refuses maps to a sentinel the table can name.
func TestGuestInterfacesFailures(t *testing.T) {
	cases := []struct {
		name string
		mod  func(g *pvefake.Guest)
		want error
	}{
		{"not configured", func(g *pvefake.Guest) { delete(g.Config, "agent") }, ErrGuestAgentNotConfigured},
		{"vm stopped", func(g *pvefake.Guest) { g.Status = "stopped" }, ErrGuestNotRunning},
		{"agent not running", func(g *pvefake.Guest) { g.Agent = pvefake.AgentNotRunning }, ErrGuestAgentUnavailable},
		{"forbidden", func(g *pvefake.Guest) { g.Agent = pvefake.AgentForbidden }, ErrForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestServer(t)
			s.AddGuest(agentVM(tc.mod))
			_, err := newTestClient(t, s).GuestInterfaces(context.Background(), vm120)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

// A stalled agent costs one request and the agent deadline, not the
// SDK's three tries with sleeps in between (#98).
func TestGuestInterfacesGivesUpAtTheAgentDeadline(t *testing.T) {
	s := newTestServer(t)
	s.AddGuest(agentVM(func(g *pvefake.Guest) { g.AgentDelay = time.Minute }))
	c := newAgentClient(t, s, 300*time.Millisecond)

	start := time.Now()
	_, err := c.GuestInterfaces(context.Background(), vm120)
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("took %s, want about the 300ms agent deadline", elapsed)
	}
	if got := countRequests(s, agentRequest); got != 1 {
		t.Fatalf("agent asked %d times, want 1", got)
	}
}

// A failure the SDK would retry is not retried for the agent.
func TestGuestInterfacesDoesNotRetry(t *testing.T) {
	s := newTestServer(t)
	s.AddGuest(agentVM(func(g *pvefake.Guest) { g.Agent = pvefake.AgentPlainError }))
	c := newAgentClient(t, s, 5*time.Second)

	start := time.Now()
	if _, err := c.GuestInterfaces(context.Background(), vm120); err == nil {
		t.Fatal("GuestInterfaces() error = nil")
	}
	if got := countRequests(s, agentRequest); got != 1 {
		t.Fatalf("agent asked %d times, want 1", got)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("took %s; a retry with sleeps happened", elapsed)
	}
}

// Proxmox VE refuses with "403 Permission check failed (...)" as its
// status line. Without a JSON body the SDK hands over exactly that line,
// so it has to count as forbidden too.
func TestIsForbiddenReadsTheStatusLine(t *testing.T) {
	cases := map[string]bool{
		"403 Permission check failed (/vms/120, VM.GuestAgent.Audit)": true,
		"403 Forbidden":             true,
		"500 Internal Server Error": false,
		"VM 120 is not running":     false,
		"agent answered 4030 bytes": false,
	}
	for msg, want := range cases {
		err := fmt.Errorf("GET /nodes/pve1/qemu/120/agent/network-get-interfaces: %w", errors.New(msg))
		if got := isForbidden(err); got != want {
			t.Errorf("isForbidden(%q) = %t, want %t", msg, got, want)
		}
	}
}

// The privilege was renamed between Proxmox VE versions, so the hint
// names both.
func TestForbiddenHintNamesBothPrivileges(t *testing.T) {
	err := interfacesError(vm120, "agent network-get-interfaces", errors.New("403 Permission check failed"))
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("error = %v, want ErrForbidden", err)
	}
	for _, want := range []string{"VM.GuestAgent.Audit", "VM.Monitor"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("hint lacks %s: %v", want, err)
		}
	}
}
