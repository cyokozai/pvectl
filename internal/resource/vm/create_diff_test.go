package vm

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// TestDiffMissingVMHasNoRemovals: a VM that does not exist has no live
// onboot, so startOnBoot must diff as "+onboot" alone (#113).
func TestDiffMissingVMHasNoRemovals(t *testing.T) {
	for _, line := range []string{"  startOnBoot: true\n", "  startOnBoot: false\n"} {
		t.Run(strings.TrimSpace(line), func(t *testing.T) {
			res, err := NewHandler().Diff(context.Background(), seededFake(), manifest(t, newVMManifest+line))
			if err != nil {
				t.Fatalf("Diff() error = %v", err)
			}
			var buf bytes.Buffer
			if err := res.Render(&buf); err != nil {
				t.Fatal(err)
			}
			for _, l := range strings.Split(buf.String(), "\n") {
				if strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---") {
					t.Errorf("removal line %q in create diff:\n%s", l, buf.String())
				}
			}
			want := "+onboot: 0\n"
			if strings.Contains(line, "true") {
				want = "+onboot: 1\n"
			}
			if !strings.Contains(buf.String(), want) {
				t.Errorf("create diff lacks %q:\n%s", want, buf.String())
			}
		})
	}
}

// TestDiffExistingVMOnbootAbsentEqualsFalse: on an existing VM a missing
// onboot still reads as 0, so startOnBoot: false is no change.
func TestDiffExistingVMOnbootAbsentEqualsFalse(t *testing.T) {
	f := seededFake()
	delete(f.Configs[100], "onboot")
	res, err := NewHandler().Diff(context.Background(), f, manifest(t, withPower("  startOnBoot: false\n")))
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	if !res.Empty() {
		t.Errorf("Diff = %+v, want empty", res.Entries)
	}
}
