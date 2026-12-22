package main

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const testToken = "0123456789abcdef0123456789abcdef"

// The test binary is also copier: background processes and command line tests start it with a
// command as the first argument.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") {
		main()
		return
	}
	_ = os.Setenv("GORACE", "atexit_sleep_ms=0") // Else each started copier takes a second to end.
	os.Exit(m.Run())
}

func startRelay(t *testing.T, tokens string) (*Relay, string) {
	t.Helper()
	relay, err := newRelay(filepath.Join(t.TempDir(), "relay.json"), tokens, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(relay)
	t.Cleanup(server.Close)
	return relay, server.URL
}

// fixture is a relay and one machine that joined it.
func fixture(t *testing.T) (*Relay, *Client) {
	t.Helper()
	relay, url := startRelay(t, testToken)
	c, err := newClient(Config{URL: url, Token: testToken, Board: "default"})
	if err != nil {
		t.Fatal(err)
	}
	newMachine(t)
	return relay, c
}

// newMachine makes this process, and the ones it starts, a machine without any state.
func newMachine(t *testing.T) {
	t.Helper()
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(state, "config"))
	t.Cleanup(func() { stopBackground(t, state) })
}

// stopBackground ends the agent and the mounts of a machine, as if it was switched off.
func stopBackground(t *testing.T, state string) {
	t.Helper()
	agents, _ := filepath.Glob(filepath.Join(state, "copier", "agent-*.lock"))
	mounts, _ := filepath.Glob(filepath.Join(state, "copier", "mounts", "*.lock"))
	for _, path := range append(agents, mounts...) {
		if lock, err := lockFile(path); err == nil {
			lock.Close() // It ended before.
			continue
		}
		b, _ := os.ReadFile(path)
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		_ = syscall.Kill(pid, syscall.SIGTERM)
		eventually(t, "end of "+path, func() bool {
			lock, err := lockFile(path)
			if err == nil {
				lock.Close()
			}
			return err == nil
		})
	}
}

func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no " + what + " after 10 s")
		}
	}
}

// copier runs the command line and returns its standard output.
func copier(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	t.Logf("copier %q: %v\n%s", args, err, stderr.String())
	return stdout.String(), err
}

func mustCopier(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	out, err := copier(t, stdin, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func textOffer(t *testing.T, text string) Offer {
	t.Helper()
	offer, err := offerFormats(map[string][]byte{"text/plain": []byte(text)})
	if err != nil {
		t.Fatal(err)
	}
	return offer
}

func (c *Client) mustPublish(t *testing.T, offer Offer) Clip {
	t.Helper()
	clip, err := c.publish(t.Context(), offer, "")
	if err != nil {
		t.Fatal(err)
	}
	return clip
}

func writeFile(t *testing.T, name, content string, mode os.FileMode) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	return name
}

// testFiles is a file and a folder with the cases that get lost first.
func testFiles(t *testing.T) []string {
	t.Helper()
	root := t.TempDir()
	file := writeFile(t, filepath.Join(root, "hello 世界 #.txt"), "file contents\x00binary", 0o600)
	folder := filepath.Join(root, "folder")
	writeFile(t, filepath.Join(folder, "run.sh"), "#!/bin/sh\n", 0o700)
	writeFile(t, filepath.Join(folder, "nothing"), "", 0o600)
	if err := os.Mkdir(filepath.Join(folder, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	return []string{file, folder}
}

func checkTestFiles(t *testing.T, file, folder string) {
	t.Helper()
	if data, err := os.ReadFile(file); err != nil || string(data) != "file contents\x00binary" {
		t.Errorf("file = %q, %v", data, err)
	}
	if info, err := os.Stat(filepath.Join(folder, "run.sh")); err != nil || info.Mode()&0o100 == 0 {
		t.Errorf("run.sh = %v, %v; want an executable", info, err)
	}
	if info, err := os.Stat(filepath.Join(folder, "nothing")); err != nil || info.Size() != 0 {
		t.Errorf("empty file = %v, %v", info, err)
	}
	if info, err := os.Stat(filepath.Join(folder, "empty")); err != nil || !info.IsDir() {
		t.Errorf("empty folder = %v, %v", info, err)
	}
}
