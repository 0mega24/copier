package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const cleanInterval = time.Hour

func isNotExist(err error) bool { return os.IsNotExist(err) }

// Replace a complete snapshot only after the new file is flushed. Readers never
// observe partially written state. The containing directory is flushed as well.
func saveJSON(path string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return saveBytes(path, b)
}

func saveBytes(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".copier-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = f.Chmod(0o600); err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func loadJSON(path string, value any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, value)
}

// A separate stable inode protects atomic-renamed snapshots across processes.
func lockFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another process holds %s: %w", path, err)
	}
	return f, nil
}

// cleanState deletes clipboard data that no offer can refer to any more. Each path is written
// when its offer is made or read, so one older than an offer's lifetime has expired.
func cleanState() {
	for _, pattern := range []string{"offers/*", "offers/index/*", "chunks/*/*", "mounts/*"} {
		paths, _ := filepath.Glob(filepath.Join(stateDir(), pattern)) // The patterns are valid.
		for _, path := range paths {
			info, err := os.Lstat(path)
			if err != nil || filepath.Base(path) == "index" || time.Since(info.ModTime()) < offerLifetime {
				continue
			}
			if err = os.RemoveAll(path); err != nil {
				fmt.Fprintln(os.Stderr, "copier: could not delete an expired copy:", err)
			}
		}
	}
}
