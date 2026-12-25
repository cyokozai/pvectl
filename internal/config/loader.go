package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// DefaultConfigDir returns the default config directory path.
func DefaultConfigDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}
	return filepath.Join(home, ".pvectl"), nil
}

// DefaultConfigPath returns the default config file path.
func DefaultConfigPath() (string, error) {
	dir, err := DefaultConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config"), nil
}

// Load reads the config from the given path.
// If the file does not exist, is empty or holds only comments, returns
// an empty config. No error quotes the file: it holds credentials.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return NewConfig(), nil
		}
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	if onlyComments(data) {
		return NewConfig(), nil
	}
	cfg, err := parse(data)
	if err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	return cfg, nil
}

// LoadDefault loads the config from the default path.
func LoadDefault() (*Config, error) {
	path, err := DefaultConfigPath()
	if err != nil {
		return nil, err
	}
	return Load(path)
}

// Save writes the config to the given path.
//
// An existing file is not regenerated from the struct: only the keys
// pvectl knows are rewritten, so comments, keys pvectl does not know,
// the key order and the indentation width are kept (#93). When that
// cannot be done without the result reading back differently from cfg,
// Save fails and the file is not touched.
//
// The file holds credentials, so it is written atomically with mode
// 0600: a temporary file in the same directory is written, synced and
// renamed over the old one. A reader never sees half a file, a failed
// write leaves the old file whole, and the new token is never on disk
// under a wider mode. When path is a symlink its target is replaced and
// the link is kept.
func Save(cfg *Config, path string) error {
	target, err := resolveSymlinks(path)
	if err != nil {
		return fmt.Errorf("failed to resolve config path: %w", err)
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	old, err := os.ReadFile(target) //nolint:gosec // the user's own config file
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to read config file: %w", err)
	}
	data, err := render(cfg, old)
	if err != nil {
		return fmt.Errorf("config file %s was not changed: %w", path, err)
	}

	tmp, err := os.CreateTemp(dir, "."+filepath.Base(target)+".tmp-*")
	if err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()

	// CreateTemp already uses 0600; say so explicitly all the same.
	if err := tmp.Chmod(0600); err != nil {
		return fmt.Errorf("failed to restrict config file permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	if err := syncFile(tmp); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("failed to replace config file: %w", err)
	}
	committed = true
	return nil
}

// syncFile flushes the temporary file before it replaces the config.
// Tests swap it to fail in the middle of a write.
var syncFile = func(f *os.File) error { return f.Sync() }

// resolveSymlinks follows path through any symlinks, including one
// whose target does not exist yet, and returns the file to replace.
func resolveSymlinks(path string) (string, error) {
	for range 40 {
		st, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return path, nil
		}
		if err != nil {
			return "", err
		}
		if st.Mode()&os.ModeSymlink == 0 {
			return path, nil
		}
		link, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(path), link)
		}
		path = link
	}
	return "", fmt.Errorf("%s: too many levels of symbolic links", path)
}

// SaveDefault saves the config to the default path.
func SaveDefault(cfg *Config) error {
	path, err := DefaultConfigPath()
	if err != nil {
		return err
	}
	return Save(cfg, path)
}

// EnsureConfigDir creates the config directory if it doesn't exist.
func EnsureConfigDir() error {
	dir, err := DefaultConfigDir()
	if err != nil {
		return err
	}
	return os.MkdirAll(dir, 0700)
}
