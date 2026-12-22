package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mustOfferFiles(t *testing.T, paths ...string) Offer {
	t.Helper()
	offer, err := offerFiles(paths)
	if err != nil {
		t.Fatal(err)
	}
	return offer
}

// largeFile has no blocks on disk. Only its last bytes are not zero.
func largeFile(t *testing.T, size int64, tail string) string {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "large.iso"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt([]byte(tail), size-int64(len(tail)))
	if err = errors.Join(err, f.Close()); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

// One of two downloads to the same place wins, and none overwrites it.
func TestSmallCopyOutlivesItsMachine(t *testing.T) {
	_, c := fixture(t)
	clip := c.mustPublish(t, mustOfferFiles(t, testFiles(t)...))
	newMachine(t)
	destination := filepath.Join(t.TempDir(), "received")
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- c.download(t.Context(), clip.Offer, destination) }()
	}
	if a, b := <-results, <-results; (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), fs.ErrExist) {
		t.Fatalf("two downloads = %v and %v, want one success", a, b)
	}
	checkTestFiles(t, filepath.Join(destination, "hello 世界 #.txt"), filepath.Join(destination, "folder"))
}

func (s *Relay) bytes() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stored
}

func needsFUSE(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/dev/fuse"); err != nil {
		t.Skip("needs /dev/fuse")
	}
	if _, err := exec.LookPath("fusermount3"); err != nil {
		t.Skip("needs fusermount3")
	}
}

func TestMountedFilesDownloadWhenTheyAreRead(t *testing.T) {
	needsFUSE(t)
	relay, c := fixture(t)
	const size, tail = 3 << 30, "the last bytes"
	large := c.mustPublish(t, mustOfferFiles(t, largeFile(t, size, tail)))
	small := c.mustPublish(t, mustOfferFiles(t, testFiles(t)...))
	before := relay.bytes()
	newMachine(t)
	paths, err := c.localPaths(small.Offer, "")
	if err != nil {
		t.Fatal(err)
	}
	checkTestFiles(t, paths[0], paths[1])
	if paths, err = c.localPaths(large.Offer, ""); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() != size || relay.bytes() != before {
		t.Fatalf("Stat() = %v, %v, and moved %d bytes", info, err, relay.bytes()-before)
	}
	got := make([]byte, len(tail))
	if _, err = f.ReadAt(got, size-int64(len(tail))); err != nil || string(got) != tail {
		t.Fatalf("read %q, %v", got, err)
	}
	if moved := relay.bytes() - before; moved != chunkSize {
		t.Fatalf("reading the end moved %d bytes, want one chunk", moved)
	}
}

func TestMountGoesAwayWithItsCopy(t *testing.T) {
	needsFUSE(t)
	_, c := fixture(t)
	offer := mustOfferFiles(t, testFiles(t)...)
	newMachine(t)
	offer.Expires = time.Now().Add(2 * time.Second).Unix()
	paths, err := c.localPaths(offer, "")
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "unmount", func() bool {
		_, err := os.Stat(filepath.Dir(paths[0]))
		return errors.Is(err, fs.ErrNotExist)
	})
}

func TestChangedFileIsNotSent(t *testing.T) {
	_, c := fixture(t)
	file := largeFile(t, maxClip+1, "end")
	clip := c.mustPublish(t, mustOfferFiles(t, file))
	writeFile(t, file, "other content", 0o600)
	t.Setenv("XDG_STATE_HOME", t.TempDir()) // The agent of the first machine goes on.
	start := time.Now()
	destination := filepath.Join(t.TempDir(), "received")
	var api *APIError
	if err := c.download(t.Context(), clip.Offer, destination); !errors.As(err, &api) || api.Status != 410 {
		t.Fatalf("download() = %v, want 410", err)
	}
	if _, err := os.Stat(destination); err == nil || time.Since(start) > longPoll {
		t.Fatalf("a failed download left files, or took %v", time.Since(start))
	}
}

func TestRelayStopsAtItsQuota(t *testing.T) {
	relay, c := fixture(t)
	relay.quota = chunkSize
	clip := c.mustPublish(t, mustOfferFiles(t, largeFile(t, maxClip+1, "end")))
	newMachine(t)
	if _, err := c.readChunk(t.Context(), clip.Offer, 0, 0); err != nil {
		t.Fatal(err)
	}
	var api *APIError
	if _, err := c.readChunk(t.Context(), clip.Offer, 0, 1); !errors.As(err, &api) || api.Status != 507 {
		t.Fatalf("second chunk = %v, want 507", err)
	}
}

func TestAgentStopsWhenItsTokenIsRefused(t *testing.T) {
	_, c := fixture(t)
	textOffer(t, "something to serve")
	c.Token = "a-token-that-was-replaced"
	if err := c.runAgent(t.Context(), func() {}); !tokenRefused(err) {
		t.Fatalf("runAgent() = %v, want the refusal", err)
	}
}

func TestOfferFilesNamesAndLinks(t *testing.T) {
	newMachine(t)
	one := writeFile(t, filepath.Join(t.TempDir(), "same.txt"), "1", 0o600)
	two := writeFile(t, filepath.Join(t.TempDir(), "same.txt"), "2", 0o600)
	offer := mustOfferFiles(t, one, two, one)
	if fmt.Sprint(offer.names()) != "[same.txt same (2).txt]" {
		t.Errorf("names = %q", offer.names())
	}
	if again := mustOfferFiles(t, one, two); again.ID != offer.ID {
		t.Error("the same copy has a new ID: sync would send it again")
	}
	own, err := os.ReadFile(filepath.Join(offerDir(offer.ID), "offer.json"))
	if err != nil || !bytes.Contains(own, []byte(one)) {
		t.Fatal("the local record has no path", err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(one, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, filepath.Dir(link)} {
		if _, err := offerFiles([]string{path}); err == nil {
			t.Errorf("followed the link in %s", path)
		}
	}
}

func TestExpiredCopiesLeaveTheDisk(t *testing.T) {
	newMachine(t)
	old := textOffer(t, "old password")
	textOffer(t, "new text")
	past := time.Now().Add(-offerLifetime - time.Minute)
	if err := os.Chtimes(offerDir(old.ID), past, past); err != nil {
		t.Fatal(err)
	}
	cleanState()
	var found strings.Builder
	err := filepath.WalkDir(stateDir(), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		found.Write(b)
		return err
	})
	if err != nil || strings.Contains(found.String(), "old password") || !strings.Contains(found.String(), "new text") {
		t.Fatal("cleanState must delete the expired copy and keep the other one", err)
	}
}

func TestCopiedFiles(t *testing.T) {
	paths := []string{"/tmp/a #1.txt", "/tmp/世界"}
	formats := map[string][]byte{}
	addFileFormats(formats, paths)
	const gnome = "x-special/gnome-copied-files"
	for name, test := range map[string]struct {
		format, data string
		want         []string
	}{
		"file manager":       {gnome, string(formats[gnome]), paths},
		"cut":                {gnome, "cut\nfile:///tmp/a", []string{"/tmp/a"}},
		"URI list":           {"text/uri-list", string(formats["text/uri-list"]), paths},
		"web link":           {"text/uri-list", "https://example.com/\r\n", nil},
		"text with a path":   {"text/plain", "file:///etc/passwd", nil},
		"file on other host": {"text/uri-list", "file://other/etc/passwd", []string{"error"}},
		"query":              {"text/uri-list", "file:///tmp/x?a=1", []string{"error"}},
		"NUL":                {"text/uri-list", "file:///tmp/%00", []string{"error"}},
		"relative":           {"text/uri-list", "file:relative", []string{"error"}},
		"link and file":      {gnome, "copy\nhttps://example.com/", []string{"error"}},
	} {
		got, err := copiedFiles(map[string][]byte{test.format: []byte(test.data)})
		if err != nil {
			got = []string{"error"}
		}
		if fmt.Sprint(got) != fmt.Sprint(test.want) {
			t.Errorf("%s: copiedFiles() = %v, %v; want %v", name, got, err, test.want)
		}
	}
}
