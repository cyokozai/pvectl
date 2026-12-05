package lxc

import (
	"context"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/resource"
)

// A manifest that pins a vmid owned by a guest with a different name
// must not be read as an update of that guest: the update sends
// hostname, so the other container would be renamed (#82).
func TestApplyVMIDOwnedByOtherGuest(t *testing.T) {
	// seededFake: vmid 201 is the container "db", vmid 101 is the VM "web-01".
	otherCT := strings.Replace(existing(2, "8G"), "vmid: 200", "vmid: 201", 1)
	otherCT = strings.Replace(otherCT, "targetNode: pve1", "targetNode: pve2", 1)
	vm := strings.Replace(existing(2, "8G"), "vmid: 200", "vmid: 101", 1)

	cases := []struct {
		name string
		doc  string
		want []string
	}{
		{"another container", otherCT, []string{"201", `"db"`, `"web-01"`}},
		{"a VM", vm, []string{"101", `"web-01"`, "qemu", "not a LinuxContainer"}},
	}
	modes := []struct {
		name string
		mode resource.DryRunMode
	}{
		{"apply", resource.DryRunNone},
		{"server dry-run", resource.DryRunServer},
	}

	for _, tc := range cases {
		for _, m := range modes {
			t.Run(tc.name+"/"+m.name, func(t *testing.T) {
				f := templateFake()
				_, err := apply(t, f, tc.doc, m.mode)
				if err == nil {
					t.Fatal("Apply() error = nil, want an error naming the vmid's owner")
				}
				for _, w := range append(tc.want, "spec.vmid") {
					if !strings.Contains(err.Error(), w) {
						t.Errorf("error %q does not mention %s", err, w)
					}
				}
				writes := len(f.Updates) + len(f.Creates) + len(f.LxcUpdates) + len(f.LxcCreates) +
					len(f.Raws) + len(f.Starts) + len(f.Stops)
				if writes != 0 {
					t.Errorf("no writes expected: lxcUpdates=%+v raws=%+v", f.LxcUpdates, f.Raws)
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
