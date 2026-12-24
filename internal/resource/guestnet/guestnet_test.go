package guestnet

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
)

func TestReason(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("x: %w", api.ErrGuestNotRunning), "<stopped>"},
		{fmt.Errorf("x: %w", api.ErrGuestAgentNotConfigured), "<no agent>"},
		{fmt.Errorf("x: %w", api.ErrGuestAgentUnavailable), "<agent not running>"},
		{fmt.Errorf("x: %w", context.DeadlineExceeded), "<timeout>"},
		{fmt.Errorf("x: %w", api.ErrForbidden), "<forbidden>"},
		{errors.New("boom"), "<error>"},
	}
	for _, tc := range cases {
		if got := Reason(tc.err); got != tc.want {
			t.Errorf("Reason(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

var sample = []api.GuestInterface{
	{Name: "lo", MAC: "00:00:00:00:00:00", Addresses: []api.IPAddress{{Address: "127.0.0.1", Family: "ipv4", Prefix: 8}, {Address: "::1", Family: "ipv6", Prefix: 128}}},
	{Name: "eth0", MAC: "bc:24:11:00:00:01", Addresses: []api.IPAddress{
		{Address: "fe80::1", Family: "ipv6", Prefix: 64},
		{Address: "2001:db8::10", Family: "ipv6", Prefix: 64},
		{Address: "192.0.2.10", Family: "ipv4", Prefix: 24},
	}},
	{Name: "eth1", MAC: "bc:24:11:00:00:02", Addresses: []api.IPAddress{{Address: "198.51.100.10", Family: "ipv4", Prefix: 24}}},
}

// Loopback and link-local are not addresses anyone can reach the guest
// at; IPv4 comes first, then IPv6, each in interface order.
func TestAddresses(t *testing.T) {
	want := []string{"192.0.2.10", "198.51.100.10", "2001:db8::10"}
	if got := Addresses(sample); !reflect.DeepEqual(got, want) {
		t.Fatalf("Addresses() = %v, want %v", got, want)
	}
}

// The structured form keeps every address of every interface except
// loopback, with its prefix.
func TestInterfaces(t *testing.T) {
	got := Interfaces(sample)
	want := []Interface{
		{Name: "eth0", MACAddress: "bc:24:11:00:00:01", IPAddresses: []string{"fe80::1/64", "2001:db8::10/64", "192.0.2.10/24"}},
		{Name: "eth1", MACAddress: "bc:24:11:00:00:02", IPAddresses: []string{"198.51.100.10/24"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Interfaces() = %+v, want %+v", got, want)
	}
}

func TestCell(t *testing.T) {
	cases := []struct {
		name   string
		addrs  []string
		static bool
		err    error
		want   string
	}{
		{"one", []string{"192.0.2.10"}, false, nil, "192.0.2.10"},
		{"more", []string{"192.0.2.10", "198.51.100.10", "2001:db8::10"}, false, nil, "192.0.2.10 (+2)"},
		{"from config", []string{"192.0.2.99"}, true, api.ErrGuestAgentUnavailable, "192.0.2.99*"},
		{"reason", nil, false, api.ErrGuestAgentNotConfigured, "<no agent>"},
		{"answered, nothing", nil, false, nil, "<none>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Cell(tc.addrs, tc.static, tc.err); got != tc.want {
				t.Fatalf("Cell() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStaticAddresses(t *testing.T) {
	cases := map[string][]string{
		"ip=192.0.2.99/24,gw=192.0.2.1":                       {"192.0.2.99"},
		"ip=dhcp":                                             nil,
		"ip=192.0.2.99/24,ip6=2001:db8::99/64":                {"192.0.2.99", "2001:db8::99"},
		"ip6=auto":                                            nil,
		"name=eth0,bridge=vmbr0,ip=manual,ip6=dhcp":           nil,
		"name=eth0,bridge=vmbr0,ip=198.51.100.7/24,type=veth": {"198.51.100.7"},
	}
	for value, want := range cases {
		if got := StaticAddresses(value); !reflect.DeepEqual(got, want) {
			t.Errorf("StaticAddresses(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestBytes(t *testing.T) {
	cases := map[uint64]string{
		0:          "0",
		512:        "512B",
		12 << 10:   "12Ki",
		201 << 20:  "201Mi",
		3 << 30:    "3.0Gi",
		1536 << 20: "1.5Gi",
		2 << 40:    "2.0Ti",
	}
	for n, want := range cases {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestJoin(t *testing.T) {
	if got := Join(nil); got != "-" {
		t.Errorf("Join(nil) = %q", got)
	}
	if got := Join([]string{"vmbr0", "", "vmbr1"}); got != "vmbr0,-,vmbr1" {
		t.Errorf("Join = %q", got)
	}
}
