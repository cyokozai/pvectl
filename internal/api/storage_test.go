package api

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/cyokozai/pvectl/test/pvefake"
)

func TestListStorage(t *testing.T) {
	s := newTestServer(t)
	s.PutNode(pvefake.Node{
		Name: "pve1", Status: "online",
		Storages: []pvefake.Storage{
			{Name: "local", Type: "dir", Content: "iso,vztmpl,backup", Used: 10 << 30, Total: 100 << 30, Avail: 90 << 30},
			{Name: "nfs", Type: "nfs", Content: "images", Shared: true, Disabled: true},
		},
	})
	c := newTestClient(t, s)

	got, err := c.ListStorage(context.Background(), "pve1")
	if err != nil {
		t.Fatalf("ListStorage() error = %v", err)
	}
	want := []StorageSummary{
		{Name: "local", Type: "dir", Content: "iso,vztmpl,backup", Active: true, Enabled: true, Used: 10 << 30, Total: 100 << 30, Avail: 90 << 30},
		{Name: "nfs", Type: "nfs", Content: "images", Shared: true},
	}
	if !slices.Equal(got, want) {
		t.Errorf("ListStorage() = %+v, want %+v", got, want)
	}
	if !s.SawRequest("GET", "/api2/json/nodes/pve1/storage") {
		t.Errorf("ListStorage did not read /nodes/pve1/storage: %v", s.Requests())
	}
}

func TestStorageReadsForbidden(t *testing.T) {
	s := newTestServer(t)
	s.PutNode(pvefake.Node{
		Name: "pve1", Status: "online", StorageDenied: true,
		Storages: []pvefake.Storage{{Name: "local", Type: "dir", Content: "iso", ContentDenied: true}},
	})
	c := newTestClient(t, s)

	if _, err := c.ListStorage(context.Background(), "pve1"); !errors.Is(err, ErrForbidden) {
		t.Errorf("ListStorage() error = %v, want ErrForbidden", err)
	}
	if _, err := c.StorageContent(context.Background(), "pve1", "local", ""); !errors.Is(err, ErrForbidden) {
		t.Errorf("StorageContent() error = %v, want ErrForbidden", err)
	}
}
