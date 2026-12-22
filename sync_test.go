package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeClipboard struct {
	packet Packet
	reads  int
	onRead func(int)
	writes int
}

func (f *fakeClipboard) ReadPacket(context.Context) (Packet, error) {
	f.reads++
	if f.onRead != nil {
		f.onRead(f.reads)
	}
	return f.packet, nil
}

func (f *fakeClipboard) WritePacket(_ context.Context, p Packet) error {
	f.packet = desktopProjection(p)
	f.writes++
	return nil
}

func textPacket(s string) Packet {
	return desktopProjection(Packet{MIME: "text/plain", Data: []byte(s)})
}

func TestSyncEchoAndNetworkWindow(t *testing.T) {
	_, c := fixture(t)
	ctx := context.Background()
	cb := &fakeClipboard{packet: textPacket("initial")}
	s := &Syncer{client: c, clipboard: cb, path: filepath.Join(t.TempDir(), "sync.json")}
	if err := s.step(ctx); err != nil {
		t.Fatal(err)
	}
	req := writeFor(c, t, "from server")
	if _, err := c.put(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := s.step(ctx); err != nil {
		t.Fatal(err)
	}
	if cb.writes != 1 || string(cb.packet.Data) != "from server" {
		t.Fatal("no desktop paste")
	}
	if err := s.step(ctx); err != nil {
		t.Fatal(err)
	}
	clips, _ := c.history(ctx)
	if len(clips) != 1 {
		t.Fatal("echo loop")
	}
	req = writeFor(c, t, "remote race")
	if _, err := c.put(ctx, req); err != nil {
		t.Fatal(err)
	}
	cb.onRead = func(n int) {
		if n == cb.reads && n == 6 {
			cb.packet = textPacket("new local")
		}
	}
	// Reads: init=1, first pull=2/3, no-op=4, race pull=5/6.
	if err := s.step(ctx); err != nil {
		t.Fatal(err)
	}
	if string(cb.packet.Data) != "new local" || cb.writes != 1 {
		t.Fatal("overwrote local change during GET")
	}
	// The first step finds the conflict, the second one sends on top of the remote copy.
	for range 2 {
		if err := s.step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	clips, _ = c.history(ctx)
	if len(clips) != 3 || string(clips[1].Data) != "remote race" || string(clips[2].Data) != "new local" {
		t.Fatalf("history after a conflict = %+v", clips)
	}
}

func TestOfflinePendingSurvivesRestart(t *testing.T) {
	_, c := fixture(t)
	ctx := context.Background()
	cb := &fakeClipboard{packet: textPacket("initial")}
	s := &Syncer{client: c, clipboard: cb, path: filepath.Join(t.TempDir(), "sync.json")}
	if err := s.step(ctx); err != nil {
		t.Fatal(err)
	}
	cb.packet = textPacket("offline screenshot metadata")
	original := c.config.URL
	c.config.URL = "http://127.0.0.1:1"
	if err := s.step(ctx); err == nil {
		t.Fatal("offline accepted")
	}
	c.config.URL = original
	restored := &Syncer{client: c, clipboard: cb, path: s.path}
	if err := loadJSON(s.path, &restored.state); err != nil {
		t.Fatal(err)
	}
	if restored.state.Pending == nil {
		t.Fatal("outbox lost")
	}
	id := restored.state.Pending.ID
	if err := restored.step(ctx); err != nil {
		t.Fatal(err)
	}
	cur, _ := c.get(ctx, 0)
	if cur.ID != id || string(cur.Data) != "offline screenshot metadata" {
		t.Fatal("did not replay pending")
	}
}

func TestSyncAdoptsCLIFileCopyWithoutEchoOrConflict(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	_, c := fixture(t)
	ctx := context.Background()
	cb := &fakeClipboard{packet: textPacket("initial")}
	s := &Syncer{client: c, clipboard: cb, path: filepath.Join(t.TempDir(), "sync.json")}
	if err := s.step(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := announceFiles(ctx, makeTestFiles(t))
	if err != nil {
		t.Fatal(err)
	}
	accepted, err := c.copyPacket(ctx, p, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	cb.packet = p
	if err := s.step(ctx); err != nil {
		t.Fatal("CLI local copy caused false conflict", err)
	}
	if s.state.Pending != nil || s.state.Revision != accepted.Revision {
		t.Fatal("did not adopt matching head")
	}
	if err := s.step(ctx); err != nil {
		t.Fatal(err)
	}
	history, err := c.history(ctx)
	if err != nil || len(history) != 1 {
		t.Fatal("echoed CLI file copy", err)
	}
}

// A clipboard that copier may not share must not reach the relay, and must not stop remote copies.
func TestSyncKeepsReceivingWhileLocalCopyIsNotShared(t *testing.T) {
	withLink := t.TempDir()
	if err := os.Symlink("/etc/hostname", filepath.Join(withLink, "link")); err != nil {
		t.Fatal(err)
	}
	for name, local := range map[string]Packet{
		"empty after a reboot":  {MIME: "text/plain"},
		"password or private":   {MIME: localOnlyMIME},
		"folder with a symlink": nativeFilePacket([]string{withLink}),
	} {
		t.Run(name, func(t *testing.T) {
			_, c := fixture(t)
			ctx := context.Background()
			cb := &announcingClipboard{raw: textPacket("before")}
			s := &Syncer{client: c, clipboard: cb, path: filepath.Join(t.TempDir(), "sync.json")}
			if err := s.step(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := c.put(ctx, writeFor(c, t, "proof")); err != nil {
				t.Fatal(err)
			}
			if err := s.step(ctx); err != nil {
				t.Fatal(err)
			}
			cb.raw = local
			if err := s.step(ctx); err != nil {
				t.Fatal(err)
			}
			if head, _ := c.get(ctx, 0); string(head.Data) != "proof" {
				t.Fatalf("relay holds %q, want the earlier copy", head.Data)
			}
			if _, err := c.put(ctx, writeFor(c, t, "next proof")); err != nil {
				t.Fatal(err)
			}
			if err := s.step(ctx); err != nil {
				t.Fatal(err)
			}
			if string(cb.raw.Data) != "next proof" {
				t.Fatalf("desktop holds %q, want the remote copy", cb.raw.Data)
			}
		})
	}
}

type announcingClipboard struct{ raw Packet }

func (f *announcingClipboard) ReadPacket(ctx context.Context) (Packet, error) {
	return announcePacket(ctx, f.raw)
}

func (f *announcingClipboard) WritePacket(_ context.Context, p Packet) error {
	f.raw = p
	return nil
}

func TestSyncSurvivesConcurrentCopies(t *testing.T) {
	_, c := fixture(t)
	cb := &fakeClipboard{packet: textPacket("before")}
	path := filepath.Join(t.TempDir(), "sync.json")
	s := &Syncer{client: c, clipboard: cb, path: path}
	if err := s.step(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.put(context.Background(), writeFor(c, t, "agent copy")); err != nil {
		t.Fatal(err)
	}
	cb.packet = textPacket("user copy")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runSync(ctx, c, cb, path, 100*time.Millisecond, "") }()
	head, err := c.next(context.Background(), 1)
	if err != nil || string(head.Data) != "user copy" {
		t.Fatalf("latest copy = %q, %v; want the user copy", head.Data, err)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal("sync stopped after a conflict:", err)
	}
}

func TestLimitCountsEachFormatOnce(t *testing.T) {
	for size, want := range map[int]bool{17 << 20: true, maxClip: true, maxClip + 1: false} {
		data := make([]byte, size)
		p := Packet{MIME: "image/png", Data: data, Formats: map[string]Format{"image/png": {Data: data, Type: "image/png", Bits: 8}}}
		if p.valid() != want {
			t.Errorf("valid() of a %d byte PNG = %v, want %v", size, !want, want)
		}
	}
}

func TestExpiredCopiesLeaveTheDisk(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, text := range []string{"old password", "new text"} {
		if _, err := announcePacket(context.Background(), textPacket(text)); err != nil {
			t.Fatal(err)
		}
		if text == "old password" {
			old := time.Now().Add(-offerLifetime - time.Minute)
			for _, pattern := range []string{"offers/*", "offers/index/*"} {
				paths, _ := filepath.Glob(filepath.Join(stateDir(), pattern))
				for _, p := range paths {
					if err := os.Chtimes(p, old, old); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	cleanState()
	var found strings.Builder
	err := filepath.WalkDir(stateDir(), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		found.Write(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(found.String(), "old password") || !strings.Contains(found.String(), "new text") {
		t.Fatal("cleanState must delete the expired copy and keep the current one")
	}
}
