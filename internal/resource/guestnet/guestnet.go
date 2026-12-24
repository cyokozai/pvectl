// Package guestnet turns what pvectl observes about a guest's network
// (api.GuestInterface, read failures, counters) into the values the
// -o wide table, describe, and status show. It is shared by the VM and
// LinuxContainer kinds: it works on api types only, so it carries no
// kind-specific decision that ADR-010 §1 would want duplicated.
package guestnet

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/cyokozai/pvectl/internal/api"
)

// Interface is one guest interface in status.interfaces: every address
// it carries except loopback, with its prefix.
type Interface struct {
	Name        string   `yaml:"name" json:"name"`
	MACAddress  string   `yaml:"macAddress,omitempty" json:"macAddress,omitempty"`
	IPAddresses []string `yaml:"ipAddresses,omitempty" json:"ipAddresses,omitempty"`
}

// Sources of status.ipAddresses.
const (
	// FromGuest means the guest reported them (QEMU guest agent, or a
	// container's /interfaces).
	FromGuest = "guest"
	// FromConfig means the guest did not answer and the addresses are
	// the static ones in the config (ipconfigN for a VM, netN ip= for a
	// container): what was asked for, not what is in use.
	FromConfig = "config"
)

// Reason is the short table cell for why a guest's addresses are
// missing. describe and -v carry the full error.
func Reason(err error) string {
	switch {
	case errors.Is(err, api.ErrGuestNotRunning):
		return "<stopped>"
	case errors.Is(err, api.ErrGuestAgentNotConfigured):
		return "<no agent>"
	case errors.Is(err, api.ErrGuestAgentUnavailable):
		return "<agent not running>"
	case errors.Is(err, context.DeadlineExceeded):
		return "<timeout>"
	case errors.Is(err, api.ErrForbidden):
		return "<forbidden>"
	default:
		return "<error>"
	}
}

// Addresses lists the addresses the guest can be reached at: loopback
// and link-local left out, IPv4 before IPv6, each in interface order.
func Addresses(ifs []api.GuestInterface) []string {
	var v4, v6 []string
	for _, ifc := range ifs {
		for _, a := range ifc.Addresses {
			ip, err := netip.ParseAddr(a.Address)
			if err != nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			if ip.Is4() {
				v4 = append(v4, ip.String())
			} else {
				v6 = append(v6, ip.String())
			}
		}
	}
	return append(v4, v6...)
}

// Interfaces is the structured form for status: every interface but the
// loopback one, every address but loopback, as CIDRs.
func Interfaces(ifs []api.GuestInterface) []Interface {
	var out []Interface
	for _, ifc := range ifs {
		item := Interface{Name: ifc.Name, MACAddress: ifc.MAC}
		loopbackOnly := len(ifc.Addresses) > 0
		for _, a := range ifc.Addresses {
			if ip, err := netip.ParseAddr(a.Address); err == nil && ip.IsLoopback() {
				continue
			}
			loopbackOnly = false
			item.IPAddresses = append(item.IPAddresses, fmt.Sprintf("%s/%d", a.Address, a.Prefix))
		}
		if loopbackOnly || ifc.Name == "lo" {
			continue
		}
		out = append(out, item)
	}
	return out
}

// Cell renders the IP column: the first address, "(+N)" for the rest,
// and "*" when the addresses come from the config rather than the guest.
// Without addresses it names the reason, or "<none>" when the guest
// answered and simply has none.
func Cell(addrs []string, fromConfig bool, err error) string {
	if len(addrs) == 0 {
		if err != nil {
			return Reason(err)
		}
		return "<none>"
	}
	cell := addrs[0]
	if fromConfig {
		cell += "*"
	}
	if len(addrs) > 1 {
		cell += fmt.Sprintf(" (+%d)", len(addrs)-1)
	}
	return cell
}

// StaticAddresses reads the static ip= and ip6= of a property string
// (a VM's ipconfigN, a container's netN), dropping dhcp, auto, manual
// and the prefix.
func StaticAddresses(value string) []string {
	var out []string
	for _, part := range strings.Split(value, ",") {
		k, v, ok := strings.Cut(part, "=")
		if !ok || (k != "ip" && k != "ip6") {
			continue
		}
		addr, _, _ := strings.Cut(v, "/")
		if ip, err := netip.ParseAddr(addr); err == nil {
			out = append(out, ip.String())
		}
	}
	return out
}

// Bytes renders a byte count in binary units, the way MEMORY is shown:
// whole numbers below a GiB, one decimal from there.
func Bytes(n uint64) string {
	switch {
	case n == 0:
		return "0"
	case n < 1<<10:
		return fmt.Sprintf("%dB", n)
	case n < 1<<20:
		return fmt.Sprintf("%dKi", n>>10)
	case n < 1<<30:
		return fmt.Sprintf("%dMi", n>>20)
	case n < 1<<40:
		return fmt.Sprintf("%.1fGi", float64(n)/(1<<30))
	default:
		return fmt.Sprintf("%.1fTi", float64(n)/(1<<40))
	}
}

// Join joins per-NIC values in netN order; an empty value shows as "-"
// so positions line up across columns, and no NIC at all is "-".
func Join(values []string) string {
	if len(values) == 0 {
		return "-"
	}
	out := make([]string, len(values))
	for i, v := range values {
		if v == "" {
			v = "-"
		}
		out[i] = v
	}
	return strings.Join(out, ",")
}

// OrDash returns s, or "-" when it is empty.
func OrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
