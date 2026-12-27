package main

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// fakeDesktop is a clipboard without a desktop.
type fakeDesktop struct {
	offer  Offer
	err    error
	writes int
	locked bool // It refuses writes.
	// prepare runs while sync fetches a remote copy.
	prepare func(Offer) error
}

func (f *fakeDesktop) Read(context.Context) (Offer, error) { return f.offer, f.err }
func (f *fakeDesktop) Prepare(offer Offer) error {
	if f.prepare != nil {
		return f.prepare(offer)
	}
	return nil
}

func (f *fakeDesktop) Write(_ context.Context, offer Offer) error {
	if f.locked {
		return errRefused
	}
	f.offer, f.err = offer, nil
	f.writes++
	return nil
}

func syncFixture(t *testing.T) (*Client, *fakeDesktop, *Syncer, func()) {
	t.Helper()
	_, c := fixture(t)
	desktop := &fakeDesktop{offer: textOffer(t, "from before sync")}
	s, err := newSyncer(c, desktop, "clipboard")
	if err != nil {
		t.Fatal(err)
	}
	step := func() {
		t.Helper()
		remote, err := c.latest(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err = s.step(t.Context(), remote); err != nil {
			t.Fatal(err)
		}
	}
	step()
	if clip, _ := c.latest(t.Context()); clip.Revision != 0 || desktop.writes != 0 {
		t.Fatal("the first start must not move old copies")
	}
	return c, desktop, s, step
}

func (c *Client) mustRead(t *testing.T) string {
	t.Helper()
	clip, err := c.latest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if clip.Revision == 0 {
		return ""
	}
	var data bytes.Buffer
	if err = c.writeFormat(t.Context(), &data, clip.Offer, ""); err != nil {
		t.Fatal(err)
	}
	return data.String()
}

func TestSyncMovesEachCopyOnce(t *testing.T) {
	c, desktop, s, step := syncFixture(t)
	remote := textOffer(t, "remote")
	c.mustPublish(t, remote)
	for range 3 {
		step()
	}
	if desktop.offer.ID != remote.ID || desktop.writes != 1 {
		t.Fatalf("desktop has %v after %d writes", desktop.offer.ID, desktop.writes)
	}
	desktop.offer = textOffer(t, "local")
	for range 3 {
		step()
	}
	if clip, _ := c.latest(t.Context()); clip.Revision != 2 || c.mustRead(t) != "local" || desktop.writes != 1 {
		t.Fatalf("relay has revision %d, %q", clip.Revision, c.mustRead(t))
	}
	// A restart, or a copy that the command line put on both sides, is not a new copy.
	restarted, err := newSyncer(c, desktop, "clipboard")
	if err != nil || restarted.state != s.state {
		t.Fatalf("state after a restart = %+v, %v", restarted, err)
	}
	desktop.offer = textOffer(t, "copy --local")
	c.mustPublish(t, desktop.offer)
	for range 2 {
		step()
	}
	if clip, _ := c.latest(t.Context()); clip.Revision != 3 || desktop.writes != 1 {
		t.Fatalf("sync repeated a copy: revision %d, %d writes", clip.Revision, desktop.writes)
	}
}

func TestSyncKeepsALocalCopyMadeDuringAFetch(t *testing.T) {
	c, desktop, _, step := syncFixture(t)
	c.mustPublish(t, textOffer(t, "remote"))
	desktop.prepare = func(Offer) error {
		desktop.offer = textOffer(t, "newer local")
		return nil
	}
	step()
	if desktop.writes != 0 || c.mustRead(t) != "newer local" {
		t.Fatalf("relay has %q after %d writes to the desktop", c.mustRead(t), desktop.writes)
	}
	if clips, _ := c.history(t.Context()); len(clips) != 2 {
		t.Fatalf("history has %d copies, want the remote one too", len(clips))
	}
}

func TestSyncReceivesWhileTheLocalCopyCannotBeShared(t *testing.T) {
	for name, problem := range map[string]error{"empty or private": errNotShared, "unreadable": errors.New("a link")} {
		t.Run(name, func(t *testing.T) {
			c, desktop, _, step := syncFixture(t)
			c.mustPublish(t, textOffer(t, "first"))
			step()
			desktop.offer, desktop.err = Offer{}, problem
			step()
			if c.mustRead(t) != "first" {
				t.Fatalf("relay has %q, want the earlier copy", c.mustRead(t))
			}
			next := textOffer(t, "next")
			c.mustPublish(t, next)
			step()
			if desktop.offer.ID != next.ID {
				t.Fatal("the remote copy did not arrive")
			}
		})
	}
}

// For example files, on a desktop where the mount does not start.
func TestSyncGoesOnAfterACopyTheDesktopCannotTake(t *testing.T) {
	c, desktop, s, _ := syncFixture(t)
	bad, good := textOffer(t, "bad"), textOffer(t, "good")
	desktop.prepare = func(offer Offer) error {
		if offer.ID == bad.ID {
			return errors.New("no mount")
		}
		return nil
	}
	desktop.offer = textOffer(t, "local")
	if err := s.step(t.Context(), c.mustPublish(t, bad)); err != nil || c.mustRead(t) != "local" {
		t.Fatalf("step() = %v, relay has %q; want the local copy", err, c.mustRead(t))
	}
	c.mustPublish(t, bad)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	tried := make(chan struct{}, 100)
	prepare := desktop.prepare
	desktop.prepare = func(offer Offer) error {
		tried <- struct{}{}
		return prepare(offer)
	}
	go func() { done <- s.run(ctx, nil) }()
	<-tried
	c.mustPublish(t, good)
	eventually(t, "copy after the bad one", func() bool {
		state := SyncState{}
		return loadJSON(s.path, &state) == nil && state.Offer == good.ID
	})
	stop()
	if err := <-done; err != nil || desktop.offer.ID != good.ID {
		t.Fatalf("run() = %v, desktop has %s", err, desktop.offer.ID)
	}
}

func TestSyncWithALockedDesktop(t *testing.T) {
	c, desktop, s, step := syncFixture(t)
	desktop.offer = textOffer(t, "from before the lock")
	step()
	desktop.locked = true
	for _, text := range []string{"first", "second", "third"} {
		remote := c.mustPublish(t, textOffer(t, text))
		for range 2 {
			if err := s.step(t.Context(), remote); !errors.Is(err, errRefused) {
				t.Fatalf("step() = %v, want %v", err, errRefused)
			}
		}
		if got := c.mustRead(t); got != text {
			t.Fatalf("relay has %q, want %q", got, text)
		}
	}
	desktop.locked = false
	step()
	if want := textOffer(t, "third"); desktop.offer.ID != want.ID || desktop.writes != 1 || c.mustRead(t) != "third" {
		t.Fatalf("after the unlock: desktop has %s after %d writes, relay has %q", desktop.offer.ID, desktop.writes, c.mustRead(t))
	}
}

func TestSyncAsksALockedDesktopLessOften(t *testing.T) {
	c, desktop, s, _ := syncFixture(t)
	s.pause = 10 * time.Millisecond
	var unlocked atomic.Bool
	var tries atomic.Int32
	desktop.prepare = func(Offer) error {
		desktop.locked = !unlocked.Load()
		tries.Add(1)
		return nil
	}
	want := textOffer(t, "made while locked")
	c.mustPublish(t, want)
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, nil) }()
	time.Sleep(time.Second)
	if n := tries.Load(); n < 3 || n > 20 { // Without longer pauses it is near 100.
		t.Errorf("%d tries in a second", n)
	}
	unlocked.Store(true)
	eventually(t, "copy after the unlock", func() bool {
		state := SyncState{}
		return loadJSON(s.path, &state) == nil && state.Offer == want.ID
	})
	stop()
	if err := <-done; err != nil || desktop.offer.ID != want.ID {
		t.Fatalf("run() = %v, desktop has %s", err, desktop.offer.ID)
	}
}

func TestSyncAfterAnOutageAndANewRelay(t *testing.T) {
	c, desktop, s, step := syncFixture(t)
	remote, _ := c.latest(t.Context())
	url := c.URL
	c.URL = "http://127.0.0.1:1"
	desktop.offer = textOffer(t, "made offline")
	if err := s.step(t.Context(), remote); err == nil {
		t.Fatal("no error without a relay")
	}
	c.URL = url
	step()
	if c.mustRead(t) != "made offline" {
		t.Fatalf("relay has %q", c.mustRead(t))
	}
	_, c.URL = startRelay(t, testToken)
	step()
	desktop.offer = textOffer(t, "for the new relay")
	step()
	if c.mustRead(t) != "for the new relay" {
		t.Fatalf("new relay has %q", c.mustRead(t))
	}
}

func TestSyncRunsUntilItIsStopped(t *testing.T) {
	c, desktop, s, _ := syncFixture(t)
	ctx, stop := context.WithCancel(t.Context())
	changed := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, changed) }()
	want := textOffer(t, "from another machine")
	c.mustPublish(t, want)
	eventually(t, "remote copy", func() bool {
		state := SyncState{}
		return loadJSON(filepath.Clean(s.path), &state) == nil && state.Offer == want.ID
	})
	stop()
	if err := <-done; err != nil || desktop.offer.ID != want.ID {
		t.Fatalf("run() = %v, desktop has %s", err, desktop.offer.ID)
	}
}
