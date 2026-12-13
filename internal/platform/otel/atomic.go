package otel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// WriteConfigAtomic writes data to path atomically using temp file in the same
// directory + fsync + rename + parent directory fsync so the collector never
// observes a partially written configuration file.
func WriteConfigAtomic(path string, data []byte, perm os.FileMode) error {
	if path == "" {
		return errors.New("otel config path is empty")
	}
	if perm == 0 {
		perm = 0o640
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create otel config dir %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".otel-collector-*.yaml.tmp")
	if err != nil {
		return fmt.Errorf("create temp otel config in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp otel config: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp otel config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("fsync temp otel config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp otel config: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename temp otel config into %s: %w", path, err)
	}
	cleanup = false

	syncDir(dir)
	return nil
}

// ReadConfigFile reads the current on-disk collector configuration, returning
// exists=false without error when the file does not exist yet.
func ReadConfigFile(path string) (data []byte, exists bool, err error) {
	if path == "" {
		return nil, false, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read otel config %s: %w", path, err)
	}
	return b, true, nil
}

func syncDir(dir string) {
	d, err := os.Open(dir)
	if err != nil {
		return
	}
	defer func() { _ = d.Close() }()
	_ = d.Sync()
}
