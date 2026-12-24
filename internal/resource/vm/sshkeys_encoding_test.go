package vm

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/cyokozai/pvectl/internal/resource"
)

// Made-up keys carrying every character that url.PathEscape leaves as
// is and Proxmox VE rejects ("+" above all: it is in about half of the
// real ed25519 public keys).
const (
	plusKeyA = "ssh-ed25519 AAAA+FAKE/KEY+A== user+a@example.test"
	plusKeyB = "ssh-ed25519 AAAAFAKE+KEY/B= b$&:;,@example.test"
)

// rxPVEURLEncoded is the "urlencoded" format of qemu-server's sshkeys.
var rxPVEURLEncoded = regexp.MustCompile(`^[-%a-zA-Z0-9_.!~*'()]*$`)

// pveEncodedPlusKeys is plusKeyA and plusKeyB written out by hand in
// that format. They hold none of "!*'()", so encoders that escape those
// and encoders that keep them agree.
const pveEncodedPlusKeys = "ssh-ed25519%20AAAA%2BFAKE%2FKEY%2BA%3D%3D%20user%2Ba%40example.test" +
	"%0Assh-ed25519%20AAAAFAKE%2BKEY%2FB%3D%20b%24%26%3A%3B%2C%40example.test"

const plusKeyList = "    sshKeys:\n      - \"" + plusKeyA + "\"\n      - \"" + plusKeyB + "\"\n"

// pveEscape spells a key without "!*'()" the way Proxmox VE does, using
// the standard library so the expectation does not come from the code
// under test.
func pveEscape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func TestSSHKeysAreSentInPVEFormat(t *testing.T) {
	doc := strings.Replace(newVMManifest, "  disks:", "  cloudInit:\n"+plusKeyList+"  disks:", 1)

	f := seededFake()
	if _, err := NewHandler().Apply(context.Background(), f, manifest(t, doc), resource.ApplyOptions{}); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	got, _ := f.Creates[0].Params["sshkeys"].(string)
	if !rxPVEURLEncoded.MatchString(got) {
		t.Errorf("sshkeys = %q, want it to match %s", got, rxPVEURLEncoded)
	}
	if got != pveEncodedPlusKeys {
		t.Errorf("sshkeys = %q, want %q", got, pveEncodedPlusKeys)
	}
	decoded, err := url.PathUnescape(got)
	if err != nil || decoded != plusKeyA+"\n"+plusKeyB {
		t.Errorf("decoded = %q, %v; want the keys byte for byte", decoded, err)
	}
}

func TestSSHKeysWithPlusMatchLive(t *testing.T) {
	doc := strings.Replace(existingVMManifest, "    sshKeys:\n      - ssh-ed25519 AAAA test@example\n", plusKeyList, 1)
	f := seededFake()
	cfg := liveConfig()
	cfg["sshkeys"] = pveEncodedPlusKeys
	f.Configs[100] = cfg

	d, err := NewHandler().Diff(context.Background(), f, manifest(t, doc))
	if err != nil {
		t.Fatalf("Diff() error = %v", err)
	}
	if !d.Empty() {
		t.Errorf("Diff = %+v, want empty", d.Entries)
	}

	spec := specFromConfig("pve1", cfg)
	if spec.CloudInit == nil || strings.Join(spec.CloudInit.SSHKeys, "\n") != plusKeyA+"\n"+plusKeyB {
		t.Errorf("live sshKeys = %+v, want the keys with their %q intact", spec.CloudInit, "+")
	}
}
