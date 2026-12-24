package api

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Telmate/proxmox-api-go/proxmox"
)

// DefaultAgentTimeout bounds one guest's interface read (#98). Proxmox
// VE itself gives up on a silent agent after its 3 second guest-ping,
// so 6 seconds leaves room for that answer to travel, and a guest that
// takes longer costs the command no more than this.
const DefaultAgentTimeout = 6 * time.Second

// More sentinels for the interface read, so a table cell can name the
// reason without parsing messages.
var (
	// ErrGuestNotRunning means the guest is stopped (or paused), so
	// there is nothing inside it to ask.
	ErrGuestNotRunning = errors.New("guest is not running")
	// ErrGuestAgentNotConfigured means the VM config does not enable the
	// QEMU guest agent (agent=0 or unset).
	ErrGuestAgentNotConfigured = errors.New("qemu guest agent not configured")
	// ErrForbidden means the API refused the read (HTTP 403): the token
	// or user lacks the privilege, e.g. VM.GuestAgent.Audit.
	ErrForbidden = errors.New("permission denied")
)

// IPAddress is one address on a guest interface.
type IPAddress struct {
	Address string
	Family  string // ipv4 | ipv6
	Prefix  int
}

// GuestInterface is one network interface as the guest sees it.
type GuestInterface struct {
	Name      string
	MAC       string
	Addresses []IPAddress
}

// GuestInterfaces implements Client. A VM is asked through its QEMU
// guest agent; a container through /lxc/{vmid}/interfaces, which needs
// no agent (ADR-010).
//
// The read is made once, never retried, and bounded by the agent
// deadline (#98): a guest that does not answer costs at most that long,
// and the SDK's retry with its 1 and 2 second sleeps never runs.
func (t *telmateClient) GuestInterfaces(ctx context.Context, ref *GuestRef) ([]GuestInterface, error) {
	ctx, cancel := context.WithTimeout(ctx, t.agentTimeout)
	defer cancel()

	if guestType(ref) == "lxc" {
		path := fmt.Sprintf("/nodes/%s/lxc/%d/interfaces", ref.Node, ref.VMID)
		body, err := t.raw().getOnce(ctx, path)
		if err != nil {
			return nil, interfacesError(ref, "container interfaces", err)
		}
		return parseLxcInterfaces(body["data"]), nil
	}

	path := fmt.Sprintf("/nodes/%s/qemu/%d/agent/network-get-interfaces", ref.Node, ref.VMID)
	body, err := t.raw().getOnce(ctx, path)
	if err != nil {
		return nil, interfacesError(ref, "agent network-get-interfaces", err)
	}
	data, _ := body["data"].(map[string]any)
	return parseAgentInterfaces(data["result"]), nil
}

// interfacesError tags an interface read failure with the sentinel for
// its cause. The deadline keeps context.DeadlineExceeded in the chain.
func interfacesError(ref *GuestRef, what string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s on guest %d: no answer in time: %w", what, ref.VMID, err)
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	switch {
	case isForbidden(err):
		return fmt.Errorf("%w: %s on guest %d (the token or user needs VM.GuestAgent.Audit for a VM, VM.Monitor on older Proxmox VE versions, and VM.Audit for a container): %w",
			ErrForbidden, what, ref.VMID, err)
	case strings.Contains(lower, "no qemu guest agent configured"):
		return fmt.Errorf("%w on vm %d: set agent=1 in the VM config (%s: %w)", ErrGuestAgentNotConfigured, ref.VMID, what, err)
	case strings.Contains(lower, "guest agent is not running"):
		return fmt.Errorf("%w on vm %d: qemu-guest-agent did not answer; make sure it is installed and running in the guest (%s: %w)",
			ErrGuestAgentUnavailable, ref.VMID, what, err)
	case strings.Contains(lower, "not running"):
		return fmt.Errorf("%w: guest %d (%s: %w)", ErrGuestNotRunning, ref.VMID, what, err)
	default:
		return fmt.Errorf("%s on guest %d: %w", what, ref.VMID, err)
	}
}

// isForbidden reports an HTTP 403. With a JSON body the SDK returns an
// ApiError with Code "403". Without one it returns the bare status
// line, which Proxmox VE words "403 Permission check failed (...)", so
// a message that starts with "403 ", or carries it after a wrapper's
// ": ", counts as well.
func isForbidden(err error) bool {
	var apiErr *proxmox.ApiError
	if errors.As(err, &apiErr) && apiErr.Code == "403" {
		return true
	}
	var apiVal proxmox.ApiError
	if errors.As(err, &apiVal) && apiVal.Code == "403" {
		return true
	}
	return rxStatus403.MatchString(err.Error())
}

// rxStatus403 finds a "403 " status line, alone or inside a wrapped
// message.
var rxStatus403 = regexp.MustCompile(`(^|: )403 `)

// parseAgentInterfaces reads the guest agent's network-get-interfaces
// result: [{name, hardware-address, ip-addresses: [{ip-address,
// ip-address-type, prefix}]}].
func parseAgentInterfaces(v any) []GuestInterface {
	rows, _ := v.([]any)
	out := make([]GuestInterface, 0, len(rows))
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ifc := GuestInterface{Name: asString(row["name"]), MAC: asString(row["hardware-address"])}
		ifc.Addresses = parseIPList(row["ip-addresses"])
		out = append(out, ifc)
	}
	return out
}

// parseLxcInterfaces reads /lxc/{vmid}/interfaces: [{name, hwaddr,
// inet, inet6}], where inet and inet6 are CIDRs. Newer Proxmox VE
// versions may also send an agent-style ip-addresses list; when present
// it is the complete one and wins.
func parseLxcInterfaces(v any) []GuestInterface {
	rows, _ := v.([]any)
	out := make([]GuestInterface, 0, len(rows))
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ifc := GuestInterface{Name: asString(row["name"]), MAC: asString(row["hwaddr"])}
		if list, ok := row["ip-addresses"]; ok {
			ifc.Addresses = parseIPList(list)
		} else {
			for _, key := range []string{"inet", "inet6"} {
				for _, cidr := range strings.Fields(strings.ReplaceAll(asString(row[key]), ",", " ")) {
					ifc.Addresses = append(ifc.Addresses, parseCIDR(cidr))
				}
			}
		}
		out = append(out, ifc)
	}
	return out
}

func parseIPList(v any) []IPAddress {
	list, _ := v.([]any)
	out := make([]IPAddress, 0, len(list))
	for _, item := range list {
		a, ok := item.(map[string]any)
		if !ok {
			continue
		}
		addr := IPAddress{Address: asString(a["ip-address"]), Family: asString(a["ip-address-type"]), Prefix: asInt(a["prefix"])}
		if addr.Family == "" {
			addr.Family = familyOf(addr.Address)
		}
		out = append(out, addr)
	}
	return out
}

func parseCIDR(cidr string) IPAddress {
	ip, prefix, _ := strings.Cut(cidr, "/")
	n, _ := strconv.Atoi(prefix)
	return IPAddress{Address: ip, Family: familyOf(ip), Prefix: n}
}

func familyOf(ip string) string {
	if strings.Contains(ip, ":") {
		return "ipv6"
	}
	return "ipv4"
}
