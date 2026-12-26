package api

import (
	"context"
	"fmt"
)

// NamedOnNodes returns the guests of guestType ("qemu" or "lxc") named
// name, as each online node lists them itself. For the first seconds
// after a create, /cluster/resources has no row for the guest at all,
// while the node's own list already has it, named (#119). Offline
// nodes are skipped: Proxmox VE cannot reach them, and their guests
// are not running anywhere a command could act on.
//
// A guest on the move can be on two nodes' lists. It is one match, as
// the node read last has it (#154).
//
// A failed read is returned, not skipped. A caller that took "not in
// any list" for "does not exist" would go on to create a duplicate.
func NamedOnNodes(ctx context.Context, c Client, guestType, name string) ([]GuestSummary, error) {
	nodes, err := c.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	var matches []GuestSummary
	index := map[int]int{} // vmid -> position in matches
	for _, n := range nodes {
		if n.Status != "online" {
			continue
		}
		guests, err := c.NodeGuests(ctx, n.Name, guestType)
		if err != nil {
			return nil, fmt.Errorf("looking up %q: %w", name, err)
		}
		for _, g := range guests {
			if g.Name != name {
				continue
			}
			if i, ok := index[g.VMID]; ok {
				matches[i] = g
				continue
			}
			index[g.VMID] = len(matches)
			matches = append(matches, g)
		}
	}
	return matches, nil
}
