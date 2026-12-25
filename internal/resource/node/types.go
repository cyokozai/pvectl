// Package node implements the read-only Node kind (#73): the cluster's
// nodes as GET /nodes reports them, with the bridges each one carries.
//
// A node exists whether or not a manifest says so, so this kind has no
// spec and implements none of the writing capabilities (ADR-006 §5):
// apply, diff and delete refuse it. It is here so that a manifest's
// spec.targetNode and networks[].bridge can be looked up with pvectl
// instead of the web UI.
package node

import (
	"github.com/cyokozai/pvectl/internal/runtime"
)

// Manifest type identity.
const (
	Group      = "pve.io"
	Version    = "v1alpha1"
	APIVersion = Group + "/" + Version
	KindName   = "Node"
)

// GroupVersionKind is the registry dispatch key for Node.
var GroupVersionKind = runtime.GVK{Group: Group, Version: Version, Kind: KindName}

// Node is the printed object. There is deliberately no spec: nothing
// about a node is declared through pvectl (ADR-005).
type Node struct {
	runtime.TypeMeta `yaml:",inline"`
	Metadata         runtime.ObjectMeta `yaml:"metadata" json:"metadata"`
	Status           *Status            `yaml:"status" json:"status"`

	// bridgesRead says the bridges were asked for (a detailed read);
	// bridgesErr is why they could not be read.
	bridgesRead bool
	bridgesErr  error
}

// Status is what the cluster reports about the node.
type Status struct {
	// State is online, offline or unknown.
	State string `yaml:"state" json:"state"`
	// The load fields are nil, and left out, when the cluster did not
	// report them.
	Uptime *int64   `yaml:"uptime,omitempty" json:"uptime,omitempty"`
	CPU    *float64 `yaml:"cpu,omitempty" json:"cpu,omitempty"`
	// Cores is the node's CPU count (maxcpu).
	Cores      *int    `yaml:"cores,omitempty" json:"cores,omitempty"`
	MemoryUsed *uint64 `yaml:"memoryUsedBytes,omitempty" json:"memoryUsedBytes,omitempty"`
	MaxMem     *uint64 `yaml:"maxMemBytes,omitempty" json:"maxMemBytes,omitempty"`

	// Bridges are the node's Linux and OVS bridges: the names a
	// manifest's networks[].bridge can take.
	Bridges []Bridge `yaml:"bridges,omitempty" json:"bridges,omitempty"`
	// BridgesError says why the bridges could not be read.
	BridgesError string `yaml:"bridgesError,omitempty" json:"bridgesError,omitempty"`
}

// Bridge is one bridge in the node's network config.
type Bridge struct {
	Name   string `yaml:"name" json:"name"`
	Type   string `yaml:"type" json:"type"`
	CIDR   string `yaml:"cidr,omitempty" json:"cidr,omitempty"`
	CIDR6  string `yaml:"cidr6,omitempty" json:"cidr6,omitempty"`
	Active bool   `yaml:"active" json:"active"`
}

// GetKind implements printer.Object.
func (n *Node) GetKind() string { return n.Kind }

// GetName implements printer.Object.
func (n *Node) GetName() string { return n.Metadata.Name }
