package main

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func makeTestFiles(t *testing.T) []string {
	t.Helper()
	root := t.TempDir()
	file := filepath.Join(root, "hello 世界 #.txt")
	if err := os.WriteFile(file, []byte("file contents\x00binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "folder")
	if err := os.MkdirAll(filepath.Join(folder, "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "nested.bin"), []byte{0, 1, 255}, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "run.sh"), []byte("#!/bin/sh\necho hi\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return []string{file, folder}
}

// checkTestFiles checks the two roots of makeTestFiles after a transfer.
func checkTestFiles(t *testing.T, paths []string) {
	t.Helper()
	if len(paths) != 2 {
		t.Fatalf("received %v, want a file and a folder", paths)
	}
	data, err := os.ReadFile(paths[0])
	if err != nil || string(data) != "file contents\x00binary" {
		t.Fatalf("file = %q, %v", data, err)
	}
	info, err := os.Stat(filepath.Join(paths[1], "run.sh"))
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("executable permission", err)
	}
	if info, err = os.Stat(filepath.Join(paths[1], "empty")); err != nil || !info.IsDir() {
		t.Fatal("empty directory lost", err)
	}
}

// One of two extractions to the same place wins, and none overwrites it.
func TestExtractNeverOverwrites(t *testing.T) {
	_, c := fixture(t)
	ctx := context.Background()
	packet, err := announceFiles(ctx, makeTestFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	offer, _ := packetOffer(packet)
	destination := filepath.Join(t.TempDir(), "received")
	var wg sync.WaitGroup
	results := make(chan []string, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if paths, err := c.extractOffer(ctx, offer, destination); err == nil {
				results <- paths
			}
		}()
	}
	wg.Wait()
	close(results)
	if len(results) != 1 {
		t.Fatalf("%d extractions succeeded, want 1", len(results))
	}
	checkTestFiles(t, <-results)
}

func TestClipboardFilePaths(t *testing.T) {
	paths := makeTestFiles(t)
	cut := nativeFilePacket(paths)
	gnome := cut.Formats["x-special/gnome-copied-files"]
	gnome.Data = bytes.Replace(gnome.Data, []byte("copy\n"), []byte("cut\n"), 1)
	cut.Formats["x-special/gnome-copied-files"] = gnome
	for name, test := range map[string]struct {
		packet Packet
		want   []string
	}{
		"copied files":             {nativeFilePacket(paths), paths},
		"cut files":                {cut, paths},
		"text that looks like one": {Packet{MIME: "text/plain", Data: []byte((&url.URL{Scheme: "file", Path: paths[0]}).String())}, nil},
		"copied web link":          {Packet{MIME: "text/uri-list", Data: []byte("https://example.com/link\r\n")}, nil},
	} {
		if got, err := clipboardFilePaths(test.packet); err != nil || fmt.Sprint(got) != fmt.Sprint(test.want) {
			t.Errorf("%s: clipboardFilePaths() = %v, %v; want %v", name, got, err, test.want)
		}
	}
	for _, uri := range []string{"file://other-host/etc/passwd", "file:///tmp/x?query=1", "file:///tmp/x#fragment", "file:///tmp/%00", "file:relative"} {
		if _, err := clipboardFilePaths(Packet{MIME: "text/uri-list", Data: []byte(uri)}); err == nil {
			t.Errorf("accepted %s", uri)
		}
	}
}

func TestDuplicateNamesAndSourceSymlinks(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ctx := context.Background()
	var names []string
	for i := range 2 {
		name := filepath.Join(t.TempDir(), "same.txt")
		if err := os.WriteFile(name, fmt.Append(nil, i), 0o600); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	packet, err := announceFiles(ctx, names)
	if err != nil {
		t.Fatal(err)
	}
	if offer, _ := packetOffer(packet); fmt.Sprint(offer.Roots) != "[same.txt same (2).txt]" {
		t.Fatalf("roots = %v", offer.Roots)
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(names[0], link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, dir} {
		if _, err := announceFiles(ctx, []string{path}); err == nil {
			t.Errorf("followed the symlink in %s", path)
		}
	}
}
