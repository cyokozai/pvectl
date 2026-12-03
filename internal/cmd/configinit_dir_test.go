package cmd

import (
	"strings"
	"testing"
)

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
