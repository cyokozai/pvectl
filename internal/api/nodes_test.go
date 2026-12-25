package api

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

func TestListNodes(t *testing.T) {
	s := newTestServer(t)
	s.AddNode("pve1", "online")
	s.AddNode("pve2", "offline")
	c := newTestClient(t, s)

	nodes, err := c.ListNodes(context.Background())
	if err != nil {
		t.Fatalf("ListNodes() error = %v", err)
	}
	// The online node reports zeroes; the offline one reports nothing.
	want := []NodeSummary{
		{Name: "pve1", Status: "online", CPU: new(0.0), MaxCPU: new(0), Mem: new(uint64(0)), MaxMem: new(uint64(0)), Uptime: new(int64(0))},
		{Name: "pve2", Status: "offline"},
	}
	if !reflect.DeepEqual(nodes, want) {
		t.Errorf("ListNodes() = %+v, want %+v", nodes, want)
	}
	if !s.SawRequest("GET", "/api2/json/nodes") {
		t.Errorf("ListNodes did not read /nodes: %v", s.Requests())
	}
}

// GET /nodes carries each online node's load: the same list, no extra
// call (#73).
func TestListNodesUsage(t *testing.T) {
	s := newTestServer(t)
	s.PutNode(pvefake.Node{
		Name: "pve1", Status: "online",
		CPU: 0.125, MaxCPU: 8, Mem: 3 << 30, MaxMem: 32 << 30, Uptime: 90061,
	})
	c := newTestClient(t, s)

	nodes, err := c.ListNodes(context.Background())
	if err != nil {
		t.Fatalf("ListNodes() error = %v", err)
	}
	want := []NodeSummary{{
		Name: "pve1", Status: "online",
		CPU: new(0.125), MaxCPU: new(8), Mem: new(uint64(3 << 30)), MaxMem: new(uint64(32 << 30)), Uptime: new(int64(90061)),
	}}
	if !reflect.DeepEqual(nodes, want) {
		t.Errorf("ListNodes() = %+v, want %+v", nodes, want)
	}
}

func TestNodeNetwork(t *testing.T) {
	s := newTestServer(t)
	s.PutNode(pvefake.Node{
		Name: "pve1", Status: "online",
		Bridges: []pvefake.Bridge{
			{Name: "vmbr0", Type: "bridge", CIDR: "192.0.2.5/24", Active: true},
			{Name: "vmbr1", Type: "OVSBridge", CIDR6: "2001:db8::5/64"},
		},
	})
	c := newTestClient(t, s)

	ifs, err := c.NodeNetwork(context.Background(), "pve1", "any_bridge")
	if err != nil {
		t.Fatalf("NodeNetwork() error = %v", err)
	}
	want := []NodeInterface{
		{Name: "vmbr0", Type: "bridge", CIDR: "192.0.2.5/24", Active: true},
		{Name: "vmbr1", Type: "OVSBridge", CIDR6: "2001:db8::5/64"},
	}
	if !slices.Equal(ifs, want) {
		t.Errorf("NodeNetwork() = %+v, want %+v", ifs, want)
	}
	if !s.SawRequest("GET", "/api2/json/nodes/pve1/network") {
		t.Errorf("NodeNetwork did not read /nodes/pve1/network: %v", s.Requests())
	}
}

func TestNodeNetworkForbidden(t *testing.T) {
	s := newTestServer(t)
	s.PutNode(pvefake.Node{Name: "pve1", Status: "online", NetworkDenied: true})
	c := newTestClient(t, s)

	_, err := c.NodeNetwork(context.Background(), "pve1", "any_bridge")
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("NodeNetwork() error = %v, want ErrForbidden", err)
	}
}
