// Package storage implements the read-only Storage kind: each node's
// storages as GET /nodes/{node}/storage reports them, and the templates
// and ISO images on them.
//
// It is here so that a manifest's rootfs.storage, disks[].storage and
// osTemplate.volid can be looked up with pvectl instead of the web UI.
// A storage is configured cluster-wide but seen per node, and one name
// can be on several nodes, so an object is one (node, storage) pair and
// "get storage local" prints every node's row (resource.MultiGetter).
//
// Like Node it has no spec and implements none of the writing
// capabilities (ADR-006 §5).
package storage

import (
	"github.com/cyokozai/pvectl/internal/runtime"
)

// Manifest type identity.
const (
	Group      = "pve.io"
	Version    = "v1alpha1"
	APIVersion = Group + "/" + Version
	KindName   = "Storage"
)

// GroupVersionKind is the registry dispatch key for Storage.
var GroupVersionKind = runtime.GVK{Group: Group, Version: Version, Kind: KindName}

// Storage is one storage as one node sees it. There is deliberately no
// spec: pvectl does not declare storages (ADR-005).
type Storage struct {
	runtime.TypeMeta `yaml:",inline"`
	Metadata         runtime.ObjectMeta `yaml:"metadata" json:"metadata"`
	Status           *Status            `yaml:"status" json:"status"`

	// readErr is set on the placeholder row of a node whose storages
	// could not be read; such a row is only ever printed as a table.
	readErr error
	// volumesRead says the content was asked for (a detailed read);
	// volumesErr is why it could not be read.
	volumesRead bool
	volumesErr  error
}

// Status is what the node reports about the storage.
type Status struct {
	Node string `yaml:"node" json:"node"`
	Type string `yaml:"type,omitempty" json:"type,omitempty"`
	// Content lists the content types the storage takes, sorted:
	// images, rootdir, vztmpl, iso, backup, snippets, import.
	Content    []string `yaml:"content,omitempty" json:"content,omitempty"`
	Active     bool     `yaml:"active" json:"active"`
	Enabled    bool     `yaml:"enabled" json:"enabled"`
	Shared     bool     `yaml:"shared" json:"shared"`
	UsedBytes  uint64   `yaml:"usedBytes,omitempty" json:"usedBytes,omitempty"`
	TotalBytes uint64   `yaml:"totalBytes,omitempty" json:"totalBytes,omitempty"`
	AvailBytes uint64   `yaml:"availBytes,omitempty" json:"availBytes,omitempty"`

	// Volumes are the container templates (vztmpl) and ISO images on the
	// storage. A volid here is what osTemplate.volid takes.
	Volumes []Volume `yaml:"volumes,omitempty" json:"volumes,omitempty"`
	// VolumesError says why the volumes could not be read.
	VolumesError string `yaml:"volumesError,omitempty" json:"volumesError,omitempty"`
}

// Volume is one template or ISO image.
type Volume struct {
	VolID     string `yaml:"volid" json:"volid"`
	Content   string `yaml:"content" json:"content"`
	Format    string `yaml:"format,omitempty" json:"format,omitempty"`
	SizeBytes uint64 `yaml:"sizeBytes,omitempty" json:"sizeBytes,omitempty"`
}

// GetKind implements printer.Object.
func (s *Storage) GetKind() string { return s.Kind }

// GetName implements printer.Object.
func (s *Storage) GetName() string { return s.Metadata.Name }
