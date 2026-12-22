package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const cleanInterval = time.Hour

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // It never fails.
	return hex.EncodeToString(b[:])
}

func digest(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

func configDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, "copier")
}

func stateDir() string {
	if s := os.Getenv("XDG_STATE_HOME"); s != "" {
		return filepath.Join(s, "copier")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".local", "state", "copier")
}

func loadJSON(path string, value any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, value)
}

func saveJSON(path string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return saveBytes(path, b)
}

// saveBytes replaces the file only after the new content is on disk, so a reader never sees half
// of it. The directory is flushed too: without that a power cut can lose the rename.
func saveBytes(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".copier-*") // Mode 0600.
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// lockFile holds a lock until the file is closed or the process ends. The file has the owner's PID.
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
	if err = f.Truncate(0); err == nil {
		_, err = fmt.Fprintln(f, os.Getpid())
	}
	return f, err
}

// deviceID is the random name of this machine. It tells a copy from here from a copy from elsewhere.
func deviceID() (string, error) {
	path := filepath.Join(stateDir(), "device.json")
	var device struct {
		ID string `json:"id"`
	}
	err := loadJSON(path, &device)
	if errors.Is(err, fs.ErrNotExist) {
		device.ID = newID()
		mine := path + "." + device.ID
		if err = saveJSON(mine, device); err != nil {
			return "", err
		}
		defer os.Remove(mine)
		// Link does not replace: when two processes start at once, both use the first ID.
		if err = os.Link(mine, path); err == nil || errors.Is(err, fs.ErrExist) {
			err = loadJSON(path, &device)
		}
	}
	if err == nil && !idPattern.MatchString(device.ID) {
		err = fmt.Errorf("%s has no valid device ID", path)
	}
	return device.ID, err
}

// cleanState deletes clipboard data that no offer can refer to any more. Each path is written
// when its offer is made or read, so one older than an offer's lifetime has expired.
func cleanState() {
	for _, pattern := range []string{"offers/*", "chunks/*/*", "mounts/*", "background.log"} {
		paths, _ := filepath.Glob(filepath.Join(stateDir(), pattern)) // The patterns are valid.
		for _, path := range paths {
			info, err := os.Lstat(path)
			if err != nil || time.Since(info.ModTime()) < offerLifetime {
				continue
			}
			if err = os.RemoveAll(path); err != nil {
				fmt.Fprintln(os.Stderr, "copier: could not delete an expired copy:", err)
			}
		}
	}
}
