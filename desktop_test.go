package main

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// These tests use the clipboard of a real desktop that nobody sees, together with the usual
// programs. make test x11 starts the X11 one.
func desktopFixture(t *testing.T) (*Client, Desktop) {
	t.Helper()
	switch os.Getenv("COPIER_TEST_DESKTOP") {
	case "wayland":
		startWayland(t)
	case "x11":
		t.Setenv("WAYLAND_DISPLAY", "")
	default:
		t.Skip("run make test wayland or make test x11")
	}
	_, c := fixture(t)
	return c, Desktop{client: c, selection: "clipboard"}
}

func startWayland(t *testing.T) {
	t.Helper()
	runtime := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", runtime)
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	cmd := exec.Command("labwc", "--config-dir", runtime)
	cmd.Env = append(os.Environ(), "WLR_BACKENDS=headless", "WLR_RENDERER=pixman", "WLR_LIBINPUT_NO_DEVICES=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		_ = cmd.Wait()
	})
	eventually(t, "Wayland desktop", func() bool {
		_, err := os.Stat(filepath.Join(runtime, "wayland-0"))
		return err == nil
	})
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
}

func onWayland() bool { return os.Getenv("WAYLAND_DISPLAY") != "" }

// otherCopy lets another program own the clipboard.
func otherCopy(t *testing.T, mime string, data []byte) {
	t.Helper()
	cmd := exec.Command("xclip", "-selection", "clipboard", "-target", mime)
	if onWayland() {
		cmd = exec.Command("wl-copy", "--type", mime)
	}
	cmd.Stdin = bytes.NewReader(data)
	if err := cmd.Run(); err != nil {
		t.Fatal(cmd.Args, err)
	}
	if !onWayland() { // xclip can end before its background process owns the clipboard.
		eventually(t, "copy from xclip", func() bool {
			out, err := exec.Command("xclip", "-selection", "clipboard", "-o", "-target", mime).Output()
			return err == nil && bytes.Equal(out, data)
		})
	}
}

// otherPaste lets another program paste. Without a type, wl-paste chooses one.
func otherPaste(t *testing.T, mime string) string {
	t.Helper()
	var args []string
	if onWayland() {
		args = []string{"wl-paste", "--no-newline"}
		if mime != "" {
			args = append(args, "--type", mime)
		}
	} else {
		args = []string{"xclip", "-selection", "clipboard", "-o"}
		if mime != "" {
			args = append(args, "-target", mime)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, args[0], args[1:]...).Output()
	if err != nil {
		t.Fatal(args, err)
	}
	return string(out)
}

func (c *Client) read(t *testing.T, offer Offer, mime string) string {
	t.Helper()
	var data bytes.Buffer
	if err := c.writeFormat(t.Context(), &data, offer, mime); err != nil {
		t.Fatal(err)
	}
	return data.String()
}

func testPicture() []byte {
	picture := []byte("\x89PNG\r\n\x1a\n")
	for range 400_000 { // More than any single X11 message or pipe holds.
		picture = append(picture, fmt.Sprint(rand.Int64())[:8]...)
	}
	return picture
}

func TestDesktopReadsOtherPrograms(t *testing.T) {
	c, desktop := desktopFixture(t)
	picture := testPicture()
	for mime, data := range map[string][]byte{"text/plain": []byte("grüße"), "image/png": picture, "application/x-test": {0, 1, 255}} {
		otherCopy(t, mime, data)
		offer, err := desktop.Read(t.Context())
		if err != nil {
			t.Fatal(mime, err)
		}
		if got := c.read(t, offer, mime); got != string(data) {
			t.Errorf("%s: read %d bytes, want %d", mime, len(got), len(data))
		}
	}
	otherCopy(t, privateMIME, []byte("secret"))
	if _, err := desktop.Read(t.Context()); err == nil {
		t.Error("read a copy that a password manager marked private")
	}
}

func TestDesktopPastesFromAnotherMachine(t *testing.T) {
	c, desktop := desktopFixture(t)
	picture := string(testPicture())
	offer, err := offerFormats(map[string][]byte{"image/png": []byte(picture), "application/x-test": []byte("extra")})
	if err != nil {
		t.Fatal(err)
	}
	c.mustPublish(t, offer)
	text := c.mustPublish(t, textOffer(t, "grüße"))
	newMachine(t)
	if err = desktop.Write(t.Context(), offer); err != nil {
		t.Fatal(err)
	}
	if got := otherPaste(t, "image/png"); got != picture {
		t.Errorf("pasted %d bytes, want the picture with %d", len(got), len(picture))
	}
	if got := otherPaste(t, "application/x-test"); got != "extra" {
		t.Errorf("pasted %q", got)
	}
	if onWayland() && otherPaste(t, "") != picture {
		t.Error("wl-paste without a type does not give the picture")
	}
	// Sync must see its own copy as the same one.
	if again, err := desktop.Read(t.Context()); err != nil || again.ID != offer.ID {
		t.Errorf("read back %s, %v; want %s", again.ID, err, offer.ID)
	}
	if err = desktop.Write(t.Context(), text.Offer); err != nil {
		t.Fatal(err)
	}
	for _, mime := range []string{"", "text/plain;charset=utf-8", "UTF8_STRING"} {
		if got := otherPaste(t, mime); got != "grüße" {
			t.Errorf("pasted %q as %q", got, mime)
		}
	}
}

func TestDesktopCopiesFiles(t *testing.T) {
	needsFUSE(t)
	c, desktop := desktopFixture(t)
	formats := map[string][]byte{}
	addFileFormats(formats, testFiles(t))
	otherCopy(t, "text/uri-list", formats["text/uri-list"])
	offer, err := desktop.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	c.mustPublish(t, offer)
	newMachine(t)
	if err = desktop.Write(t.Context(), offer); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for uri := range strings.FieldsSeq(otherPaste(t, "text/uri-list")) {
		u, err := url.Parse(uri)
		if err != nil || !strings.HasPrefix(u.Path, stateDir()) {
			t.Fatalf("pasted %q, %v; want a file of this machine", uri, err)
		}
		paths = append(paths, filepath.Clean(u.Path))
	}
	checkTestFiles(t, paths[0], paths[1])
}

// Many copies in a row also show that the compositor may use the number of an old offer again.
func TestDesktopWatchSeesEveryCopy(t *testing.T) {
	c, desktop := desktopFixture(t)
	screen, err := openDisplay("clipboard")
	if err != nil {
		t.Fatal(err)
	}
	defer screen.close()
	ctx, stop := context.WithCancel(t.Context())
	changed := make(chan struct{}, 100)
	done := make(chan error, 1)
	go func() { done <- screen.watch(ctx, func() { changed <- struct{}{} }) }()
	<-changed
	for i := range 40 {
		text := fmt.Sprint("copy ", i)
		otherCopy(t, "text/plain", []byte(text))
		select {
		case <-changed:
		case <-time.After(5 * time.Second):
			t.Fatal("no event for", text)
		}
		eventually(t, text, func() bool {
			offer, err := desktop.Read(t.Context())
			return err == nil && c.read(t, offer, "text/plain") == text
		})
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
