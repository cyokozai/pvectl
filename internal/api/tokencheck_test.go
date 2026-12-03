package api

import (
	"strings"
	"testing"
)

func TestValidateToken(t *testing.T) {
	good := []string{
		"root@pam!pvectl=00000000-0000-0000-0000-000000000000",
		"ci@pve!a=b",
	}
	bad := []string{
		"", "secret-only", "root@pam=x", "@pam!id=x", "root@!id=x", "root@pam!=x",
		"root@pam!id=", "root@pam!id=with space",
	}
	for _, s := range good {
		if err := ValidateToken(s); err != nil {
			t.Errorf("ValidateToken(%q) = %v, want nil", s, err)
		}
	}
	for _, s := range bad {
		err := ValidateToken(s)
		if err == nil {
			t.Errorf("ValidateToken(%q) = nil, want an error", s)
			continue
		}
		// The message names the expected form and never echoes the input.
		if !strings.Contains(err.Error(), "user@realm!tokenid=secret") {
			t.Errorf("ValidateToken(%q) = %v", s, err)
		}
		if s != "" && strings.Contains(err.Error(), s) {
			t.Errorf("ValidateToken(%q) echoes its input: %v", s, err)
		}
	}
}
