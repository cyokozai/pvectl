package lxc

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// TestDiffMissingContainerHasNoRemovals: a container that does not
// exist has no live unprivileged / onboot / features, so they diff as
// additions alone (#113).
func TestDiffMissingContainerHasNoRemovals(t *testing.T) {
	doc := newCT(volidForm + "  startOnBoot: true\n  features:\n    nesting: true\n")
	res, err := NewHandler().Diff(context.Background(), templateFake(), manifest(t, doc))
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	var buf bytes.Buffer
	if err := res.Render(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "-") && !strings.HasPrefix(l, "---") {
			t.Errorf("removal line %q in create diff:\n%s", l, out)
		}
	}
	for _, want := range []string{"+unprivileged: 1\n", "+onboot: 1\n", "+features: nesting=1\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("create diff lacks %q:\n%s", want, out)
		}
	}
}

// TestDiffExistingContainerOnbootAbsentEqualsFalse: on an existing
// container a missing onboot still reads as 0.
func TestDiffExistingContainerOnbootAbsentEqualsFalse(t *testing.T) {
	f := seededFake()
	delete(f.Configs[200], "onboot")
	res, err := NewHandler().Diff(context.Background(), f, manifest(t, withPower("  startOnBoot: false\n")))
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	if !res.Empty() {
		t.Errorf("Diff = %+v, want empty", res.Entries)
	}
}
