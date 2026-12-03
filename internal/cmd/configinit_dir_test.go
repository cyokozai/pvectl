//go:build !windows

package cmd

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestWarnOpenDir(t *testing.T) {
	t.Run("own directory open to others warns with chmod", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		warnOpenDir(&out, dir)
		if !strings.Contains(out.String(), "chmod 700") {
			t.Fatalf("want chmod advice, got %q", out.String())
		}
	})

	t.Run("own private directory is silent", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		warnOpenDir(&out, dir)
		if out.Len() != 0 {
			t.Fatalf("want no output, got %q", out.String())
		}
	})

	t.Run("sticky shared directory never gets chmod advice", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o777|os.ModeSticky); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		warnOpenDir(&out, dir)
		if strings.Contains(out.String(), "chmod") {
			t.Fatalf("must not advise chmod on a sticky directory, got %q", out.String())
		}
	})

	t.Run("directory owned by someone else never gets chmod advice", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(dir, 65534, 65534); err != nil {
			t.Skipf("cannot chown (not root): %v", err)
		}
		var out bytes.Buffer
		warnOpenDir(&out, dir)
		if strings.Contains(out.String(), "chmod") {
			t.Fatalf("must not advise chmod on another user's directory, got %q", out.String())
		}
	})
}

func TestCheckServerURLMessage(t *testing.T) {
	err := checkServerURL("")
	if err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("empty input: want 'required' message, got %v", err)
	}
	err = checkServerURL("ftp://x")
	if err == nil || !strings.Contains(err.Error(), "https:// or http://") {
		t.Fatalf("want message naming both schemes, got %v", err)
	}
}
