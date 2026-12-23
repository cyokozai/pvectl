// Package pubkeyfile reads SSH public keys from a file named in a
// manifest (spec.cloudInit.sshKeysFrom, spec.root.sshKeysFrom).
//
// Public keys are not secrets, so this is deliberately not secretref:
// the file may hold several keys (an authorized_keys-style list), and
// a relative path is anchored at the manifest, not at the shell.
package pubkeyfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnreadable means the reference is well-formed but the file is
// missing, unreadable, or holds no key. Callers treat it as "the
// manifest is fine, this machine is not" (as secretref.ErrUnresolved).
var ErrUnreadable = errors.New("ssh key file could not be read")

// Ref is the manifest form of a key-file reference:
//
//	sshKeysFrom:
//	  file: ~/.ssh/id_ed25519.pub
type Ref struct {
	File string `yaml:"file" json:"file"`
}

// Validate checks the syntax of a path without touching the disk.
func Validate(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("names no file (expected file: /path/to/key.pub)")
	}
	return nil
}

// Resolve returns the location Read opens: "~" and "~/..." are the home
// directory, a relative path is relative to baseDir (the directory of
// the manifest), or to the working directory when baseDir is empty (a
// manifest read from stdin).
func Resolve(path, baseDir string) (string, error) {
	switch {
	case path == "~" || strings.HasPrefix(path, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%w: cannot expand ~: %s", ErrUnreadable, err)
		}
		return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
	case filepath.IsAbs(path):
		return path, nil
	case baseDir != "":
		return filepath.Join(baseDir, path), nil
	default:
		return filepath.Abs(path)
	}
}

// Read returns the public keys in the file, one per non-empty line.
// Blank lines and lines starting with "#" are skipped. A file that
// holds a private key is refused, so a wrong path cannot ship one to
// the cluster.
func Read(path, baseDir string) ([]string, error) {
	full, err := Resolve(path, baseDir)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(full) //nolint:gosec // the path is the user's own manifest
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrUnreadable, err)
	}
	var keys []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "-----BEGIN") {
			return nil, fmt.Errorf("%s holds a private key, not a public key; point at the .pub file", full)
		}
		keys = append(keys, line)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: file %s holds no key", ErrUnreadable, full)
	}
	return keys, nil
}
