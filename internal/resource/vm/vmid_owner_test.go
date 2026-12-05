package vm

import (
	"context"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/resource"
)

// A manifest that pins a vmid owned by a guest with a different name
// must not be read as an update of that guest: the update sends name,
// so the other guest would be renamed (#82).
func TestApplyVMIDOwnedByOtherGuest(t *testing.T) {
	// seededFake: vmid 101 is the VM "db", vmid 200 is the container "ct-1".
	otherVM := strings.Replace(existingVMManifest, "vmid: 100", "vmid: 101", 1)
	otherVM = strings.Replace(otherVM, "targetNode: pve1", "targetNode: pve2", 1)
	container := strings.Replace(existingVMManifest, "vmid: 100", "vmid: 200", 1)

	cases := []struct {
		name string
		doc  string
		want []string
	}{
		{"another VM", otherVM, []string{"101", `"db"`, `"web-server"`}},
		{"a container", container, []string{"200", `"ct-1"`, `"web-server"`, "lxc"}},
	}
	modes := []struct {
		name string
		opts resource.ApplyOptions
	}{
		{"apply", resource.ApplyOptions{}},
		{"server dry-run", resource.ApplyOptions{DryRun: resource.DryRunServer}},
	}

	for _, tc := range cases {
		for _, m := range modes {
			t.Run(tc.name+"/"+m.name, func(t *testing.T) {
				f := seededFake()
				_, err := apply(t, f, tc.doc, m.opts)
				if err == nil {
					t.Fatal("Apply() error = nil, want an error naming the vmid's owner")
				}
				for _, w := range append(tc.want, "spec.vmid") {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q does not mention %s", err, w)
					}
				}
				if len(f.Updates)+len(f.Creates)+len(f.Raws)+len(f.Starts)+len(f.Stops) != 0 {
					t.Errorf("no writes expected: updates=%+v creates=%+v raws=%+v", f.Updates, f.Creates, f.Raws)
				}
			})
		}
		t.Run(tc.name+"/diff", func(t *testing.T) {
			_, err := NewHandler().Diff(context.Background(), seededFake(), manifest(t, tc.doc))
			if err == nil {
				t.Fatal("Diff() error = nil, want an error naming the vmid's owner")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not mention %s", err, w)
				}
			}
		})
	}
}
