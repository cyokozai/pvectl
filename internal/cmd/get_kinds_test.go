package cmd

import (
	"strings"
	"testing"
)

// get with no type names the kinds it accepts and fails, like kubectl,
// without calling the API (#79).
func TestGetWithoutTypeListsKinds(t *testing.T) {
	e := newEnv(t)
	err := e.run(t, "get")
	if err == nil {
		t.Fatalf("get with no type succeeded; stdout:\n%s", e.stdout.String())
	}
	msg := err.Error()
	for _, want := range []string{
		"specify the type of resource", "KIND", "NAMES",
		"VirtualMachine", "vm, vms", "LinuxContainer", "lxc, ct", "Node", "Storage",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error lacks %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "requires at least") {
		t.Errorf("error is still cobra's arg-count message:\n%s", msg)
	}
	if e.lastServer != "" {
		t.Errorf("get with no type reached the server %q", e.lastServer)
	}
}
