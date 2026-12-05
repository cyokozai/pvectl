package vm

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/resource/guestnet"
	"github.com/cyokozai/pvectl/internal/runtime"
)

// newVMFromSummary builds a list-level VM object from /cluster/resources
// data only (no per-VM config fetch).
func newVMFromSummary(g api.GuestSummary) *VM {
	vmid := g.VMID
	return &VM{
		TypeMeta: runtime.TypeMeta{APIVersion: APIVersion, Kind: KindName},
		Metadata: runtime.ObjectMeta{Name: g.Name},
		Spec: Spec{
			TargetNode: g.Node,
			VMID:       &vmid,
			Resources: Resources{
				CPU:    CPU{Cores: g.MaxCPU},
				Memory: int(g.MaxMem / (1 << 20)),
			},
			Tags: g.Tags,
		},
		Status: statusFromSummary(g),
	}
}

// newVMFromConfig builds the full, round-trippable VM object from the
// guest's raw config plus its cluster summary.
func newVMFromConfig(g api.GuestSummary, cfg map[string]any) *VM {
	vmid := g.VMID
	spec := specFromConfig(g.Node, cfg)
	spec.VMID = &vmid
	name := cfgString(cfg, "name")
	if name == "" {
		name = g.Name
	}
	status := statusFromSummary(g)
	status.Networks = networksFromConfig(cfg)
	return &VM{
		TypeMeta: runtime.TypeMeta{APIVersion: APIVersion, Kind: KindName},
		Metadata: runtime.ObjectMeta{Name: name},
		Spec:     spec,
		Status:   status,
	}
}

func statusFromSummary(g api.GuestSummary) *Status {
	return &Status{
		VMID:       g.VMID,
		Node:       g.Node,
		State:      g.Status,
		Uptime:     g.Uptime,
		CPU:        g.CPU,
		VCPUs:      g.MaxCPU,
		MaxMem:     g.MaxMem,
		MemoryUsed: g.Mem,
		Disk:       g.Disk,
		MaxDisk:    g.MaxDisk,
		DiskRead:   g.DiskRead,
		DiskWrite:  g.DiskWrite,
		NetIn:      g.NetIn,
		NetOut:     g.NetOut,
		HA:         g.HAState,
		Lock:       g.Lock,
		Pool:       g.Pool,
		Template:   g.Template,
	}
}

// networksFromConfig lists every NIC of the config in netN order, with
// what the hypervisor knows about it.
func networksFromConfig(cfg map[string]any) []NetworkStatus {
	var nets []NetworkStatus
	for key, raw := range cfg {
		value, ok := raw.(string)
		if !ok || !rxNetKey.MatchString(key) {
			continue
		}
		n := parseNetValue(value)
		ns := NetworkStatus{
			Name:       key,
			Model:      n.Model,
			MACAddress: n.MAC,
			Bridge:     n.Opts["bridge"],
			Trunks:     n.Opts["trunks"],
			Firewall:   n.Opts["firewall"] == "1",
			Rate:       n.Opts["rate"],
			LinkDown:   n.Opts["link_down"] == "1",
		}
		ns.VLAN, _ = strconv.Atoi(n.Opts["tag"])
		ns.MTU, _ = strconv.Atoi(n.Opts["mtu"])
		ns.Queues, _ = strconv.Atoi(n.Opts["queues"])
		nets = append(nets, ns)
	}
	sort.Slice(nets, func(i, j int) bool { return netIndex(nets[i].Name) < netIndex(nets[j].Name) })
	return nets
}

// netIndex orders net10 after net9.
func netIndex(key string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(key, "net"))
	return n
}

// staticAddresses are the static addresses of every ipconfigN, in
// order: what cloud-init was asked to set, used when the agent gives
// nothing (ADR-009 §4).
func staticAddresses(cfg map[string]any) []string {
	var out []string
	for i := 0; i < 32; i++ {
		out = append(out, guestnet.StaticAddresses(cfgString(cfg, fmt.Sprintf("ipconfig%d", i)))...)
	}
	return out
}

// specFromConfig reverse-converts a raw Proxmox config into the
// manifest spec shape. Write-only values (cipassword) never round-trip.
func specFromConfig(node string, cfg map[string]any) Spec {
	spec := Spec{
		TargetNode:  node,
		Description: cfgString(cfg, "description"),
		Resources: Resources{
			CPU: CPU{
				Cores:   cfgInt(cfg, "cores"),
				Sockets: cfgInt(cfg, "sockets"),
				Type:    normalizeCPUType(cfgString(cfg, "cpu")),
			},
			Memory: cfgInt(cfg, "memory"),
		},
		// onboot is exported as an explicit startOnBoot (a missing key
		// is 0). runStrategy is left out (Manual): live carries the
		// current power state, not an intent, so export never asks
		// apply to start or stop anything.
		StartOnBoot: startOnBootFromOnboot(cfgInt(cfg, "onboot")),
		Tags:        splitSortTags(cfgString(cfg, "tags")),
	}

	for key, raw := range cfg {
		value, ok := raw.(string)
		if !ok {
			continue
		}
		switch {
		case rxDiskKey.MatchString(key):
			if disk, ok := diskFromValue(key, value); ok {
				spec.Disks = append(spec.Disks, disk)
			}
		case rxNetKey.MatchString(key):
			spec.Networks = append(spec.Networks, netFromValue(key, value))
		}
	}
	sort.Slice(spec.Disks, func(i, j int) bool { return spec.Disks[i].Name < spec.Disks[j].Name })
	sort.Slice(spec.Networks, func(i, j int) bool { return spec.Networks[i].Name < spec.Networks[j].Name })

	ci := CloudInit{
		User:       cfgString(cfg, "ciuser"),
		IPConfig:   cfgString(cfg, "ipconfig0"),
		Nameserver: cfgString(cfg, "nameserver"),
	}
	if keys := cfgString(cfg, "sshkeys"); keys != "" {
		for _, key := range strings.Split(decodeSSHKeys(keys), "\n") {
			if key = strings.TrimSpace(key); key != "" {
				ci.SSHKeys = append(ci.SSHKeys, key)
			}
		}
	}
	if ci.User != "" || ci.IPConfig != "" || ci.Nameserver != "" || len(ci.SSHKeys) > 0 {
		spec.CloudInit = &ci
	}
	return spec
}

// startOnBootFromOnboot maps the live onboot flag to an explicit
// startOnBoot: 1 is true, anything else (absent included) is false.
func startOnBootFromOnboot(onboot int) *bool {
	on := onboot == 1
	return &on
}

// diskFromValue parses a live disk value; cloud-init drives and CD-ROMs
// report ok=false.
func diskFromValue(key, value string) (Disk, bool) {
	if strings.Contains(value, "cloudinit") || strings.Contains(value, "media=cdrom") {
		return Disk{}, false
	}
	d := parseDiskValue(value)
	return Disk{
		Name:    key,
		Size:    bytesToSizeString(d.SizeBytes),
		Storage: d.Storage,
		Format:  d.Opts["format"],
		Cache:   d.Opts["cache"],
	}, true
}

func netFromValue(key, value string) Network {
	n := parseNetValue(value)
	net := Network{
		Name:   key,
		Bridge: n.Opts["bridge"],
		Model:  n.Model,
	}
	// An untagged NIC leaves tag out rather than writing `tag: 0`: the
	// output then stays round-trippable without claiming the key.
	if tag, err := strconv.Atoi(n.Opts["tag"]); err == nil && tag > 0 {
		net.Tag = &tag
	}
	return net
}

// bytesToSizeString renders bytes the way manifests write sizes.
func bytesToSizeString(bytes int64) string {
	switch {
	case bytes <= 0:
		return ""
	case bytes%(1<<30) == 0:
		return fmt.Sprintf("%dG", bytes/(1<<30))
	case bytes%(1<<20) == 0:
		return fmt.Sprintf("%dM", bytes/(1<<20))
	default:
		return fmt.Sprintf("%dK", bytes/(1<<10))
	}
}

func splitSortTags(s string) []string {
	if s == "" {
		return nil
	}
	tags := strings.Split(s, ";")
	sort.Strings(tags)
	return tags
}

func cfgString(cfg map[string]any, key string) string {
	switch v := cfg[key].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", v)
	}
}

func cfgInt(cfg map[string]any, key string) int {
	switch v := cfg[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		i, _ := strconv.Atoi(v)
		return i
	default:
		return 0
	}
}
