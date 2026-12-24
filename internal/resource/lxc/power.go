package lxc

import (
	"context"
	"fmt"

	"github.com/cyokozai/pvectl/internal/api"
)

// Power-state convergence, duplicated from internal/resource/vm on
// purpose (ADR-010 §1): it is extracted once a third kind exists.

// powerAction is the transition runStrategy asks for, if any.
type powerAction string

const (
	powerNone  powerAction = ""
	powerStart powerAction = "start"
	powerStop  powerAction = "stop"
)

// wantsPowerConvergence reports whether a strategy has an opinion about
// the power state. Manual (the default) does not, and so costs no API
// call either.
func wantsPowerConvergence(s RunStrategy) bool {
	return s == RunStrategyAlways || s == RunStrategyHalted
}

// plannedPowerFor reports the transition runStrategy wants given the
// live power state (status/current's "status").
func plannedPowerFor(s RunStrategy, status string) powerAction {
	if !wantsPowerConvergence(s) {
		return powerNone
	}
	running := status == "running"
	switch {
	case s == RunStrategyAlways && !running:
		return powerStart
	case s == RunStrategyHalted && running:
		return powerStop
	default:
		return powerNone
	}
}

// plannedPower reads the live power state and reports the transition
// spec.runStrategy wants. The state comes from status/current, not the
// cluster row: /cluster/resources is refreshed by pvestatd only every
// few seconds, so right after a start or stop it still reports the old
// state and apply would answer "unchanged" (#109). Manual and an
// undeclared runStrategy read nothing.
func plannedPower(ctx context.Context, c api.Client, spec *Spec, ref *api.GuestRef) (powerAction, error) {
	if !wantsPowerConvergence(spec.RunStrategy) {
		return powerNone, nil
	}
	status, err := c.GuestStatus(ctx, ref)
	if err != nil {
		return powerNone, err
	}
	return plannedPowerFor(spec.RunStrategy, status), nil
}

// applyPower performs the planned transition.
func applyPower(ctx context.Context, c api.Client, action powerAction, ref *api.GuestRef) error {
	switch action {
	case powerStart:
		return c.StartGuest(ctx, ref)
	case powerStop:
		return c.StopGuest(ctx, ref)
	default:
		return nil
	}
}

// reconcilePower reads the live power state and performs the transition
// spec.runStrategy wants. A container is created stopped, and Proxmox's
// own start=1 is not used, so the power state is handled in one place.
func reconcilePower(ctx context.Context, c api.Client, spec *Spec, ref *api.GuestRef) error {
	action, err := plannedPower(ctx, c, spec, ref)
	if err != nil {
		return err
	}
	return applyPower(ctx, c, action, ref)
}

// summaryByID returns the cluster-level row for a vmid: the pool and
// the owner of a vmid, which GuestRef alone does not carry.
func summaryByID(ctx context.Context, c api.Client, vmid int) (*api.GuestSummary, error) {
	guests, err := c.ListGuests(ctx)
	if err != nil {
		return nil, err
	}
	for _, g := range guests {
		if g.VMID == vmid {
			return &g, nil
		}
	}
	return nil, fmt.Errorf("vmid %d: %w", vmid, api.ErrNotFound)
}
