// Package vm implements the VirtualMachine resource kind (Proxmox VE
// qemu guests): manifest schema, conversion to flat API params,
// live-state normalization, and the resource.Handler wiring.
package vm

import (
	"github.com/cyokozai/pvectl/internal/pubkeyfile"
	"github.com/cyokozai/pvectl/internal/resource/guestnet"
	"github.com/cyokozai/pvectl/internal/runtime"
)

// Manifest type identity.
const (
	Group   = "pve.io"
	Version = "v1alpha1"
	// APIVersion is the manifest apiVersion, i.e. Group/Version.
	APIVersion = Group + "/" + Version
	KindName   = "VirtualMachine"
)

// GroupVersionKind is the registry dispatch key for VirtualMachine.
var GroupVersionKind = runtime.GVK{Group: Group, Version: Version, Kind: KindName}

// Spec is the VirtualMachine manifest spec.
type Spec struct {
	// TargetNode is the node the VM lives on. Required. Immutable.
	TargetNode string `yaml:"targetNode" json:"targetNode"`
	// VMID pins the numeric id. Optional on create (next free id is
	// used); immutable afterwards.
	VMID *int `yaml:"vmid,omitempty" json:"vmid,omitempty"`
	// Clone names a source VM/template to clone from. Create-time only.
	Clone string `yaml:"clone,omitempty" json:"clone,omitempty"`
	// FullClone makes the clone independent of the source. Create-time only.
	FullClone bool `yaml:"fullClone,omitempty" json:"fullClone,omitempty"`
	// Pool assigns the VM to a resource pool. Create-time only.
	Pool        string     `yaml:"pool,omitempty" json:"pool,omitempty"`
	Description string     `yaml:"description,omitempty" json:"description,omitempty"`
	Resources   Resources  `yaml:"resources,omitempty" json:"resources,omitempty"`
	Disks       []Disk     `yaml:"disks,omitempty" json:"disks,omitempty"`
	Networks    []Network  `yaml:"networks,omitempty" json:"networks,omitempty"`
	CloudInit   *CloudInit `yaml:"cloudInit,omitempty" json:"cloudInit,omitempty"`
	// RunStrategy is the desired power state apply converges to.
	// Defaults to Manual, which leaves the power state alone. It never
	// touches onboot; that is StartOnBoot's job.
	RunStrategy RunStrategy `yaml:"runStrategy,omitempty" json:"runStrategy,omitempty"`
	// StartOnBoot sets onboot: true is 1, false is 0. Leaving it out
	// keeps onboot unmanaged: it is neither generated nor compared.
	StartOnBoot *bool    `yaml:"startOnBoot,omitempty" json:"startOnBoot,omitempty"`
	Tags        []string `yaml:"tags,omitempty" json:"tags,omitempty"`
	// Raw is the escape hatch for Proxmox API config keys pvectl does
	// not model yet (ADR-006 §7). Keys are flat API keys and values are
	// passed through unvalidated. Declaring a key pvectl already
	// generates from a typed field is an error.
	Raw map[string]string `yaml:"raw,omitempty" json:"raw,omitempty"`
}

// RunStrategy says what power state apply should converge the VM to
// (ADR-005 §3). It is a desired state, not a one-shot command: the
// imperative verbs live in `pvectl start` / `stop`.
type RunStrategy string

// The three run strategies.
const (
	// RunStrategyHalted stops the VM if it is running.
	RunStrategyHalted RunStrategy = "Halted"
	// RunStrategyAlways starts the VM if it is stopped.
	RunStrategyAlways RunStrategy = "Always"
	// RunStrategyManual is the default: apply never touches the power
	// state.
	RunStrategyManual RunStrategy = "Manual"
)

// runStrategies lists the accepted values for error messages.
var runStrategies = []RunStrategy{RunStrategyHalted, RunStrategyAlways, RunStrategyManual}

// Resources holds CPU and memory sizing.
type Resources struct {
	CPU CPU `yaml:"cpu,omitempty" json:"cpu,omitempty"`
	// Memory in MB.
	Memory int `yaml:"memory,omitempty" json:"memory,omitempty"`
}

// CPU describes the virtual CPU.
type CPU struct {
	Cores   int `yaml:"cores,omitempty" json:"cores,omitempty"`
	Sockets int `yaml:"sockets,omitempty" json:"sockets,omitempty"`
	// Type is the emulated CPU type, e.g. "host" or "kvm64".
	Type string `yaml:"type,omitempty" json:"type,omitempty"`
}

// Disk is one virtual disk in a bus slot.
type Disk struct {
	// Name is the bus slot, e.g. "scsi0" or "virtio0".
	Name string `yaml:"name" json:"name"`
	// Size like "32G". Grows are applied via resize; shrinking errors.
	Size    string `yaml:"size" json:"size"`
	Storage string `yaml:"storage" json:"storage"`
	Format  string `yaml:"format,omitempty" json:"format,omitempty"`
	Cache   string `yaml:"cache,omitempty" json:"cache,omitempty"`
}

// Network is one virtual NIC.
type Network struct {
	// Name is the interface slot, e.g. "net0".
	Name   string `yaml:"name" json:"name"`
	Bridge string `yaml:"bridge" json:"bridge"`
	// Model defaults to virtio.
	Model string `yaml:"model,omitempty" json:"model,omitempty"`
	// Tag is the VLAN tag (1-4094). Leaving it out keeps the tag
	// unmanaged: it is not compared and the live tag is carried over.
	// 0 declares "no tag": a live tag shows up as a diff and is removed.
	Tag *int `yaml:"tag,omitempty" json:"tag,omitempty"`
}

// CloudInit configures the cloud-init drive and its settings.
type CloudInit struct {
	User string `yaml:"user,omitempty" json:"user,omitempty"`
	// PasswordFrom points at the password instead of carrying it:
	// "env:VARIABLE" or "file:/path/to/file". It is resolved when apply
	// runs, so no plaintext password ever enters the manifest. The value
	// is write-only — the API masks cipassword, so it is set on create
	// but never diffed or updated.
	PasswordFrom string   `yaml:"passwordFrom,omitempty" json:"passwordFrom,omitempty"`
	SSHKeys      []string `yaml:"sshKeys,omitempty" json:"sshKeys,omitempty"`
	// SSHKeysFrom reads the public keys from a file instead of carrying
	// them: `sshKeysFrom: {file: ~/.ssh/id_ed25519.pub}`. A relative path
	// is relative to the manifest; "~" is the home directory. It is
	// read when apply or diff runs and compared with the live keys like
	// sshKeys; `get -o yaml` still prints the keys as sshKeys. Setting
	// both sshKeys and sshKeysFrom is an error.
	SSHKeysFrom *pubkeyfile.Ref `yaml:"sshKeysFrom,omitempty" json:"sshKeysFrom,omitempty"`
	// IPConfig like "ip=dhcp" or "ip=10.0.0.5/24,gw=10.0.0.1".
	IPConfig   string `yaml:"ipConfig,omitempty" json:"ipConfig,omitempty"`
	Nameserver string `yaml:"nameserver,omitempty" json:"nameserver,omitempty"`
	// Storage for the cloud-init drive; defaults to the first disk's storage.
	Storage string `yaml:"storage,omitempty" json:"storage,omitempty"`

	// resolvedPassword holds what PasswordFrom pointed at, filled in by
	// apply. Unexported so it can never be read from or written to a
	// manifest.
	resolvedPassword string
	// resolvedSSHKeys holds the keys SSHKeysFrom pointed at, filled in
	// by resolveSSHKeys. Unexported for the same reason.
	resolvedSSHKeys []string
}

// sshKeys returns the keys to send: the declared list, or what
// sshKeysFrom resolved to.
func (ci *CloudInit) sshKeys() []string {
	if len(ci.SSHKeys) > 0 {
		return ci.SSHKeys
	}
	return ci.resolvedSSHKeys
}

// Status is the live state reported under a VM object. It is observed,
// never declared: apply ignores it (ADR-006 §8), so it can carry what
// the -o wide table shows, in full and as structure. The usage values
// come from the cluster list; networks from the config; interfaces and
// ipAddresses from the guest agent, which is only asked for -o wide,
// yaml and json (ADR-009 §4).
type Status struct {
	VMID   int     `yaml:"vmid" json:"vmid"`
	Node   string  `yaml:"node" json:"node"`
	State  string  `yaml:"state" json:"state"`
	Uptime int64   `yaml:"uptime,omitempty" json:"uptime,omitempty"`
	CPU    float64 `yaml:"cpu,omitempty" json:"cpu,omitempty"`
	// VCPUs is what the cluster counts: sockets x cores, or vcpus.
	VCPUs  int    `yaml:"vcpus,omitempty" json:"vcpus,omitempty"`
	MaxMem uint64 `yaml:"maxMemBytes,omitempty" json:"maxMemBytes,omitempty"`

	MemoryUsed uint64 `yaml:"memoryUsedBytes,omitempty" json:"memoryUsedBytes,omitempty"`
	Disk       uint64 `yaml:"diskBytes,omitempty" json:"diskBytes,omitempty"`
	MaxDisk    uint64 `yaml:"maxDiskBytes,omitempty" json:"maxDiskBytes,omitempty"`
	DiskRead   uint64 `yaml:"diskReadBytes,omitempty" json:"diskReadBytes,omitempty"`
	DiskWrite  uint64 `yaml:"diskWriteBytes,omitempty" json:"diskWriteBytes,omitempty"`
	NetIn      uint64 `yaml:"netInBytes,omitempty" json:"netInBytes,omitempty"`
	NetOut     uint64 `yaml:"netOutBytes,omitempty" json:"netOutBytes,omitempty"`
	HA         string `yaml:"ha,omitempty" json:"ha,omitempty"`
	Lock       string `yaml:"lock,omitempty" json:"lock,omitempty"`
	Pool       string `yaml:"pool,omitempty" json:"pool,omitempty"`
	Template   bool   `yaml:"template,omitempty" json:"template,omitempty"`

	// Networks is every NIC in the config, in netN order.
	Networks []NetworkStatus `yaml:"networks,omitempty" json:"networks,omitempty"`
	// ConfigError says why a detailed read could not read the config.
	ConfigError string `yaml:"configError,omitempty" json:"configError,omitempty"`

	// Interfaces is what the guest agent reports, loopback left out.
	Interfaces []guestnet.Interface `yaml:"interfaces,omitempty" json:"interfaces,omitempty"`
	// IPAddresses are the addresses the VM can be reached at: IPv4
	// first, loopback and link-local left out (ADR-009 §4).
	IPAddresses []string `yaml:"ipAddresses,omitempty" json:"ipAddresses,omitempty"`
	// IPAddressesFrom is guest (the agent answered) or config (it did
	// not, and these are the static ipconfigN addresses).
	IPAddressesFrom string `yaml:"ipAddressesFrom,omitempty" json:"ipAddressesFrom,omitempty"`
	// IPAddressesError says why the agent gave no addresses.
	IPAddressesError string `yaml:"ipAddressesError,omitempty" json:"ipAddressesError,omitempty"`
}

// NetworkStatus is one NIC as the config describes it: the parts the
// hypervisor sets, which the manifest's spec.networks does not all model.
type NetworkStatus struct {
	Name       string `yaml:"name" json:"name"`
	Model      string `yaml:"model,omitempty" json:"model,omitempty"`
	MACAddress string `yaml:"macAddress,omitempty" json:"macAddress,omitempty"`
	Bridge     string `yaml:"bridge,omitempty" json:"bridge,omitempty"`
	VLAN       int    `yaml:"vlan,omitempty" json:"vlan,omitempty"`
	Trunks     string `yaml:"trunks,omitempty" json:"trunks,omitempty"`
	Firewall   bool   `yaml:"firewall" json:"firewall"`
	// Rate is the bandwidth limit in MB/s, as the config writes it.
	Rate     string `yaml:"rate,omitempty" json:"rate,omitempty"`
	LinkDown bool   `yaml:"linkDown,omitempty" json:"linkDown,omitempty"`
	MTU      int    `yaml:"mtu,omitempty" json:"mtu,omitempty"`
	Queues   int    `yaml:"queues,omitempty" json:"queues,omitempty"`
}

// VM is the printable, manifest-shaped object returned by Get/List.
// Its yaml/json form round-trips into apply -f.
type VM struct {
	runtime.TypeMeta `yaml:",inline"`
	Metadata         runtime.ObjectMeta `yaml:"metadata" json:"metadata"`
	Spec             Spec               `yaml:"spec" json:"spec"`
	Status           *Status            `yaml:"status,omitempty" json:"status,omitempty"`

	// configErr is why a detailed read could not read the config.
	configErr error
	// network is set by a detailed read.
	network *guestNetwork
}

// GetKind implements printer.Object.
func (v *VM) GetKind() string { return v.Kind }

// GetName implements printer.Object.
func (v *VM) GetName() string { return v.Metadata.Name }
