package lxc

import (
	"context"
	"io"

	"github.com/cyokozai/pvectl/internal/api"
	"github.com/cyokozai/pvectl/internal/printer"
	"github.com/cyokozai/pvectl/internal/resource"
)

// The verbs as a command runs them: find the guest by name, then act.

func findNamed(ctx context.Context, c api.Client, name string) (*resource.Guest, error) {
	return resource.FindGuest(ctx, c, resource.LinuxContainer, resource.GuestNamed(name))
}

func (h *Handler) getNamed(ctx context.Context, c api.Client, name string) (printer.Object, error) {
	g, err := findNamed(ctx, c, name)
	if err != nil {
		return nil, err
	}
	return h.Get(ctx, c, g, resource.ReadOptions{})
}

func (h *Handler) describeNamed(ctx context.Context, c api.Client, name string, w io.Writer) error {
	g, err := findNamed(ctx, c, name)
	if err != nil {
		return err
	}
	return h.Describe(ctx, c, g, w)
}

func (h *Handler) deleteNamed(ctx context.Context, c api.Client, name string) error {
	g, err := findNamed(ctx, c, name)
	if err != nil {
		return err
	}
	return h.Delete(ctx, c, g)
}

func (h *Handler) startNamed(ctx context.Context, c api.Client, name string) error {
	g, err := findNamed(ctx, c, name)
	if err != nil {
		return err
	}
	return h.Start(ctx, c, g)
}

func (h *Handler) stopNamed(ctx context.Context, c api.Client, name string) error {
	g, err := findNamed(ctx, c, name)
	if err != nil {
		return err
	}
	return h.Stop(ctx, c, g)
}
