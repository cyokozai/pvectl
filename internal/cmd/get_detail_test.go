package cmd

import (
	"errors"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/api"
)

// yaml and json print spec, which apply reads back. A row whose config
// could not be read would carry a spec built from the cluster list
// (maxcpu as cores, no disks or NICs), and applying it would change the
// guest. So those outputs fail, naming the guest and the cause, and
// print no spec at all. The tables only show cells, so they go on with
// the reason in the row.
func TestGetSpecOutputsFailWhenAConfigCannotBeRead(t *testing.T) {
	setups := map[string]func(e *testEnv){
		"vm": func(e *testEnv) {
			e.fake.Err = map[string]error{"QemuConfig": errors.New("403 Permission check failed")}
		},
		"ct": func(e *testEnv) {
			e.fake.AddGuest(api.GuestSummary{VMID: 300, Name: "ct-web", Node: "pve1", Type: "lxc", Status: "running", MaxCPU: 8, MaxMem: 512 << 20},
				map[string]any{"hostname": "ct-web", "memory": "512"})
			e.fake.Err = map[string]error{"LxcConfig": errors.New("403 Permission check failed")}
		},
	}
	names := map[string]string{"vm": "web-server", "ct": "ct-web"}

	for kind, setup := range setups {
		for _, format := range []string{"yaml", "json"} {
			t.Run(kind+" "+format, func(t *testing.T) {
				e := newEnv(t)
				setup(e)
				err := e.run(t, "get", kind, "-o", format)
				if err == nil {
					t.Fatalf("get %s -o %s succeeded; stdout:\n%s", kind, format, e.stdout.String())
				}
				if !strings.Contains(err.Error(), names[kind]) || !strings.Contains(err.Error(), "403 Permission check failed") {
					t.Errorf("error = %v, want the guest name and the cause", err)
				}
				if out := e.stdout.String(); strings.Contains(out, "spec") {
					t.Errorf("printed a spec anyway:\n%s", out)
				}
			})
		}
		t.Run(kind+" wide", func(t *testing.T) {
			e := newEnv(t)
			setup(e)
			if err := e.run(t, "get", kind, "-o", "wide"); err != nil {
				t.Fatalf("get %s -o wide: %v", kind, err)
			}
			if out := e.stdout.String(); !strings.Contains(out, names[kind]) || !strings.Contains(out, "<error>") {
				t.Errorf("wide lacks the row or its reason:\n%s", out)
			}
		})
	}
}
