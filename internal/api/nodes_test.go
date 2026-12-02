package api

import (
	"context"
	"slices"
	"testing"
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
	want := []NodeSummary{{Name: "pve1", Status: "online"}, {Name: "pve2", Status: "offline"}}
	if !slices.Equal(nodes, want) {
		t.Errorf("ListNodes() = %+v, want %+v", nodes, want)
	}
	if !s.SawRequest("GET", "/api2/json/nodes") {
		t.Errorf("ListNodes did not read /nodes: %v", s.Requests())
	}
}
