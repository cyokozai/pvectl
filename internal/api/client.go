// Package api wraps the Telmate proxmox-api-go SDK behind a narrow
// interface owned by pvectl. Nothing outside this package imports the
// SDK, so upstream churn (the SDK has no semver releases) is absorbed
// here. All mutating calls block until the underlying Proxmox task
// (UPID) completes and surface its exit status as an error.
package api

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/cyokozai/pvectl/internal/config"
	"github.com/cyokozai/pvectl/internal/secretref"
	"github.com/cyokozai/pvectl/internal/verbose"
)

// Sentinel errors for callers to match with errors.Is.
var (
	// ErrNotFound means no guest matched the name or vmid.
	ErrNotFound = errors.New("not found")
	// ErrAmbiguousName means several guests share the requested name;
	// the caller should identify the guest by vmid instead.
	ErrAmbiguousName = errors.New("ambiguous name")
	// ErrGuestAgentUnavailable means the QEMU guest agent did not
	// answer: it is switched off in the VM config, not installed in the
	// guest, or not running.
	ErrGuestAgentUnavailable = errors.New("qemu guest agent unavailable")
	// ErrExecTimeout means a guest command did not finish inside the
	// allotted window. The command keeps running inside the guest.
	ErrExecTimeout = errors.New("guest command did not finish in time")
)

// GuestSummary is one row of /cluster/resources?type=vm.
type GuestSummary struct {
	VMID   int
	Name   string
	Node   string
	Type   string // qemu | lxc
	Status string
	Pool   string
	Tags   []string
	CPU    float64 // current usage fraction
	MaxCPU int
	Mem    uint64
	MaxMem uint64
	Uptime int64

	// Observed by the node, carried by the same list (#97). Byte
	// counters, the I/O ones since the guest started.
	Disk      uint64
	MaxDisk   uint64
	NetIn     uint64
	NetOut    uint64
	DiskRead  uint64
	DiskWrite uint64
	// HAState is the HA manager's state ("" when not HA-managed).
	HAState string
	// Lock is the guest's config lock (backup, migrate, ...), if any.
	Lock     string
	Template bool
}

// StorageVolume is one row of /nodes/{node}/storage/{storage}/content.
type StorageVolume struct {
	VolID   string
	Content string
	Format  string
	Size    uint64
}

// StorageSummary is one row of /nodes/{node}/storage: a storage as
// that node sees it. The sizes are reported for an active storage only.
type StorageSummary struct {
	Name    string
	Type    string // dir | lvmthin | zfspool | nfs | cephfs ...
	Content string // comma list as Proxmox VE writes it: iso,vztmpl,...
	Active  bool
	Enabled bool
	Shared  bool
	Used    uint64
	Total   uint64
	Avail   uint64
}

// NodeSummary is one row of /nodes. The load fields are reported for
// an online node only; an offline one leaves them zero.
type NodeSummary struct {
	Name   string
	Status string  // online | offline | unknown
	CPU    float64 // current usage fraction
	MaxCPU int
	Mem    uint64
	MaxMem uint64
	Uptime int64
}

// NodeInterface is one row of /nodes/{node}/network: an interface as
// the node's network config describes it.
type NodeInterface struct {
	Name   string
	Type   string // bridge | OVSBridge | eth | bond | vlan ...
	CIDR   string
	CIDR6  string
	Active bool
}

// GuestRef identifies a guest precisely enough to build API paths.
type GuestRef struct {
	VMID int
	Node string
	Type string // qemu | lxc
}

// ExecStatus is one sample of /agent/exec-status: the guest agent runs
// commands asynchronously, so a command is observed through repeated
// reads until Exited flips.
type ExecStatus struct {
	// Exited reports whether the guest-side command has finished. Every
	// other field is only meaningful once it is true.
	Exited bool
	// ExitCode is the guest-side exit status of a normally terminated
	// command.
	ExitCode int
	// Signal is the signal that killed the command; Signaled says
	// whether the agent reported one instead of an exit code.
	Signal   int
	Signaled bool

	Stdout string
	Stderr string
	// OutTruncated / ErrTruncated are set when the guest agent's capture
	// buffer overflowed and the streams above are incomplete.
	OutTruncated bool
	ErrTruncated bool
}

// Client is pvectl's seam to the Proxmox VE API. Resource handlers are
// tested against a fake implementation of this interface.
type Client interface {
	// ListGuests returns all qemu VMs and lxc containers in the cluster.
	ListGuests(ctx context.Context) ([]GuestSummary, error)
	// FindGuest resolves a guest by name. Returns ErrNotFound or
	// ErrAmbiguousName when the name matches zero or several guests.
	FindGuest(ctx context.Context, name string) (*GuestRef, error)
	// GuestByID resolves a guest by vmid. Returns ErrNotFound.
	GuestByID(ctx context.Context, vmid int) (*GuestRef, error)

	// QemuConfig returns the raw current config of a qemu VM.
	QemuConfig(ctx context.Context, ref *GuestRef) (map[string]any, error)
	// CreateQemu creates a VM from flat Proxmox params and waits for the task.
	CreateQemu(ctx context.Context, node string, vmid int, params map[string]any) error
	// UpdateQemuConfig PUTs the given keys to the VM config and waits.
	UpdateQemuConfig(ctx context.Context, ref *GuestRef, params map[string]any) error
	// CloneQemu clones src; params take the raw clone endpoint keys
	// (newid, name, target, full, pool, description) and waits.
	CloneQemu(ctx context.Context, src *GuestRef, params map[string]any) error

	// LxcConfig returns the raw current config of an lxc container.
	// (GET /nodes/{node}/lxc/{vmid}/config)
	LxcConfig(ctx context.Context, ref *GuestRef) (map[string]any, error)
	// CreateLxc creates a container from flat Proxmox params and waits
	// for the task. vmid is sent as part of the params.
	// (POST /nodes/{node}/lxc)
	CreateLxc(ctx context.Context, node string, vmid int, params map[string]any) error
	// UpdateLxcConfig PUTs the given keys to the container config and
	// waits if a task is returned; Proxmox usually answers null here.
	// (PUT /nodes/{node}/lxc/{vmid}/config)
	UpdateLxcConfig(ctx context.Context, ref *GuestRef, params map[string]any) error

	// ListStorage returns the storages a node sees. A refused read
	// matches ErrForbidden. (GET /nodes/{node}/storage)
	ListStorage(ctx context.Context, node string) ([]StorageSummary, error)
	// StorageContent lists volumes on a storage, filtered by content type
	// ("vztmpl" etc., "" for all). A refused read matches ErrForbidden.
	// (GET /nodes/{node}/storage/{storage}/content?content=...)
	StorageContent(ctx context.Context, node, storage, content string) ([]StorageVolume, error)
	// DownloadURL asks the node to download a file into the storage and
	// waits for the task. params take the raw endpoint keys: content,
	// filename, url, checksum, checksum-algorithm.
	// (POST /nodes/{node}/storage/{storage}/download-url)
	DownloadURL(ctx context.Context, node, storage string, params map[string]any) error

	// DeleteGuest removes a guest and waits for the task.
	DeleteGuest(ctx context.Context, ref *GuestRef) error
	// StartGuest starts a guest and waits for the task.
	StartGuest(ctx context.Context, ref *GuestRef) error
	// StopGuest force-stops a guest and waits for the task.
	StopGuest(ctx context.Context, ref *GuestRef) error
	// GuestStatus returns a guest's power state ("running", "stopped")
	// as the node sees it now. (GET /nodes/{node}/{qemu|lxc}/{vmid}/status/current)
	// ListGuests carries a status too, but /cluster/resources is
	// refreshed by pvestatd only every few seconds, so right after a
	// start or stop it still reports the old state (#109).
	GuestStatus(ctx context.Context, ref *GuestRef) (string, error)

	// MigrateGuest moves a guest to the target node and waits for the
	// task. online selects live migration for a running guest.
	MigrateGuest(ctx context.Context, ref *GuestRef, target string, online bool) error

	// GuestExec starts a command inside the guest through the QEMU guest
	// agent and returns the guest-side pid. It does not wait: the API is
	// asynchronous, so callers poll GuestExecStatus (or call ExecWait,
	// which does both).
	GuestExec(ctx context.Context, ref *GuestRef, command []string) (int, error)
	// GuestExecStatus samples a command previously started by GuestExec.
	GuestExecStatus(ctx context.Context, ref *GuestRef, pid int) (*ExecStatus, error)

	// GuestInterfaces returns the guest's network interfaces as seen
	// from inside: through the QEMU guest agent for a VM
	// (GET /nodes/{node}/qemu/{vmid}/agent/network-get-interfaces), or
	// GET /nodes/{node}/lxc/{vmid}/interfaces for a container. One
	// attempt, bounded by Options.AgentTimeout. Failures match
	// ErrGuestNotRunning, ErrGuestAgentNotConfigured,
	// ErrGuestAgentUnavailable, ErrForbidden or
	// context.DeadlineExceeded with errors.Is.
	GuestInterfaces(ctx context.Context, ref *GuestRef) ([]GuestInterface, error)

	// ListNodes returns the cluster's nodes. (GET /nodes)
	ListNodes(ctx context.Context) ([]NodeSummary, error)
	// NodeGuests returns the guests of one type ("qemu" or "lxc") as
	// the node lists them itself. Unlike ListGuests it does not wait for
	// pvestatd, so a guest created a moment ago is already there, named
	// (#119). Only VMID, Name, Node, Type and Status are filled. A
	// refused read matches ErrForbidden.
	// (GET /nodes/{node}/qemu, GET /nodes/{node}/lxc)
	NodeGuests(ctx context.Context, node, guestType string) ([]GuestSummary, error)
	// NodeNetwork returns a node's interfaces of one type, e.g.
	// "any_bridge" ("" for all). A refused read matches ErrForbidden.
	// (GET /nodes/{node}/network?type=...)
	NodeNetwork(ctx context.Context, node, ifaceType string) ([]NodeInterface, error)

	// NextID asks the cluster for the next free vmid.
	NextID(ctx context.Context) (int, error)

	// Raw exposes path-level API access for resources this interface
	// does not model yet. It reuses the same session and task waiting.
	Raw() RawClient
}

// RawClient is the escape hatch for unmodeled endpoints (M3/M4).
type RawClient interface {
	Get(ctx context.Context, path string) (map[string]any, error)
	PostTask(ctx context.Context, path string, params map[string]any) error
	PutTask(ctx context.Context, path string, params map[string]any) error
	DeleteTask(ctx context.Context, path string) error
}

// Options tune the connection.
type Options struct {
	// TaskTimeout bounds how long mutating calls wait for task
	// completion. Zero means 5 minutes.
	TaskTimeout time.Duration
	// AgentTimeout bounds one GuestInterfaces call. Zero means
	// DefaultAgentTimeout.
	AgentTimeout time.Duration
	// Logger receives the -v debug output. Nil (the -v=0 case) makes
	// every log call a no-op and leaves the HTTP stack untouched.
	Logger *verbose.Logger

	// tlsConfig and httpHeaders are the node's connection settings
	// (#81), resolved by New so that a bad CA file or an unresolvable
	// header fails before anything is sent.
	tlsConfig   *tls.Config
	httpHeaders string
}

// tlsOr returns the TLS settings New resolved, or fallback for a client
// built without New.
func (o Options) tlsOr(fallback *tls.Config) *tls.Config {
	if o.tlsConfig != nil {
		return o.tlsConfig
	}
	return fallback
}

// DefaultTaskTimeout is used when Options.TaskTimeout is zero.
const DefaultTaskTimeout = 5 * time.Minute

// New connects to the node with the user's credentials and returns the
// Telmate-backed Client. Password users are logged in eagerly so
// credential problems surface here.
func New(ctx context.Context, node config.Node, user config.User, opts Options) (Client, error) {
	tlsConfig, err := buildTLSConfig(node)
	if err != nil {
		return nil, err
	}
	headers, err := buildHeaders(node)
	if err != nil {
		return nil, err
	}
	// Header values may be credentials (a Cloudflare Access secret);
	// the logger masks them before the first request is logged.
	pairs := make([]string, 0, 2*len(headers))
	for _, h := range headers {
		opts.Logger.Secret(h.value)
		pairs = append(pairs, h.name, h.value)
	}
	opts.tlsConfig = tlsConfig
	opts.httpHeaders = strings.Join(pairs, ",")
	return newTelmateClient(ctx, node, user, opts)
}

// buildTLSConfig turns a node's certificate settings into a TLS config
// (#81):
//
//   - certificateAuthority: its certificates are the only trusted roots
//   - tlsServerName: the name checked (and sent as SNI) instead of the host
//   - pinnedSHA256: the server's own certificate must match one; without
//     certificateAuthority the pin replaces the chain and name check
//   - insecureSkipTLSVerify: no check at all (Validate keeps it apart
//     from the two above)
func buildTLSConfig(node config.Node) (*tls.Config, error) {
	cfg := &tls.Config{ //nolint:gosec // InsecureSkipVerify is an explicit opt-in via config
		InsecureSkipVerify: node.InsecureSkipTLSVerify,
		ServerName:         node.TLSServerName,
	}
	if node.CertificateAuthority != "" {
		data, err := os.ReadFile(node.CertificateAuthority)
		if err != nil {
			return nil, fmt.Errorf("certificateAuthority: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(data) {
			return nil, fmt.Errorf("certificateAuthority: %s holds no PEM certificate", node.CertificateAuthority)
		}
		cfg.RootCAs = pool
	}
	if len(node.PinnedSHA256) == 0 {
		return cfg, nil
	}

	pins := make(map[[sha256.Size]byte]bool, len(node.PinnedSHA256))
	for _, p := range node.PinnedSHA256 {
		b, err := config.ParsePin(p)
		if err != nil {
			return nil, fmt.Errorf("pinnedSHA256: %w", err)
		}
		pins[[sha256.Size]byte(b)] = true
	}
	roots := cfg.RootCAs
	verifyChain := roots != nil
	// The standard check is done below, by hand, so that a pin alone
	// can stand in for it.
	cfg.InsecureSkipVerify = true
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("tls: the server sent no certificate")
		}
		leaf := cs.PeerCertificates[0]
		if verifyChain {
			inter := x509.NewCertPool()
			for _, c := range cs.PeerCertificates[1:] {
				inter.AddCert(c)
			}
			if _, err := leaf.Verify(x509.VerifyOptions{
				Roots: roots, Intermediates: inter, DNSName: cs.ServerName,
			}); err != nil {
				return &tls.CertificateVerificationError{UnverifiedCertificates: cs.PeerCertificates, Err: err}
			}
		}
		// Only the server's own certificate counts: any other in the
		// chain is public and could be replayed by someone else.
		sum := sha256.Sum256(leaf.Raw)
		if !pins[sum] {
			return fmt.Errorf("tls: the server certificate (SHA-256 %s) matches no pinnedSHA256 entry", fingerprint(sum))
		}
		return nil
	}
	return cfg, nil
}

// fingerprint writes a digest the way openssl prints it, so it can be
// compared with `openssl x509 -fingerprint -sha256` or pasted as a pin.
func fingerprint(sum [sha256.Size]byte) string {
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

type headerPair struct{ name, value string }

// buildHeaders resolves a node's extra headers (#81). A valueFrom
// reference is read here, when the client is made.
func buildHeaders(node config.Node) ([]headerPair, error) {
	out := make([]headerPair, 0, len(node.Headers))
	for _, h := range node.Headers {
		if err := config.CheckHeaderName(h.Name); err != nil {
			return nil, fmt.Errorf("headers: %w", err)
		}
		value := h.Value
		if h.ValueFrom != "" {
			v, err := secretref.Resolve(h.ValueFrom)
			if err != nil {
				return nil, fmt.Errorf("header %q: valueFrom: %w", h.Name, err)
			}
			value = v
		}
		if err := config.CheckHeaderValue(value); err != nil {
			return nil, fmt.Errorf("header %q: %w", h.Name, err)
		}
		out = append(out, headerPair{name: h.Name, value: value})
	}
	return out, nil
}
