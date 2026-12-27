package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

const retryPause = 3 * time.Second

// writeError means that the desktop did not take a copy. A locked one can refuse for hours.
type writeError struct{ error }

func (e writeError) Unwrap() error { return e.error }

// Clipboard is the desktop side of sync. Tests use a fake one.
type Clipboard interface {
	Read(ctx context.Context) (Offer, error)
	// Prepare does the slow part of Write: it mounts the files.
	Prepare(offer Offer) error
	Write(ctx context.Context, offer Offer) error
}

// Syncer keeps one desktop clipboard and one board the same. The newest copy wins on both sides.
type Syncer struct {
	client    *Client
	clipboard Clipboard
	path      string
	state     SyncState
	problem   string
	pause     time.Duration // The first pause after a failed step.
}

// SyncState is what the desktop and the relay had in common last.
type SyncState struct {
	Epoch    string `json:"epoch"`
	Revision uint64 `json:"revision"`
	Offer    string `json:"offer"`
}

func newSyncer(c *Client, clipboard Clipboard, selection string) (*Syncer, error) {
	s := &Syncer{client: c, clipboard: clipboard, pause: retryPause}
	s.path = filepath.Join(stateDir(), "sync-"+c.namespace()+"-"+selection+".json")
	if err := loadJSON(s.path, &s.state); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *Syncer) save(revision uint64, offer string) error {
	s.state.Revision, s.state.Offer = revision, offer
	return saveJSON(s.path, s.state)
}

// read returns the desktop's copy. An empty, private or unreadable one gives false: it is not
// shared, but copies from other machines still arrive.
func (s *Syncer) read(ctx context.Context) (Offer, bool) {
	offer, err := s.clipboard.Read(ctx)
	problem := ""
	if err != nil && !errors.Is(err, errNotShared) {
		problem = err.Error()
	}
	if problem != "" && problem != s.problem && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "copier: this copy is not shared:", problem)
	}
	s.problem = problem
	return offer, err == nil
}

// step compares the desktop with the newest copy of the relay and moves one copy at most.
func (s *Syncer) step(ctx context.Context, remote Clip) error {
	if s.state.Epoch != remote.Epoch {
		// First start, or a new relay database. Old content stays where it is.
		local, _ := s.read(ctx)
		s.state.Epoch = remote.Epoch
		return s.save(remote.Revision, local.ID)
	}
	arrived := remote.Revision > s.state.Revision && remote.Offer.ID != s.state.Offer
	var problem error
	if arrived {
		// Before the read, so that little time is left for a local copy to get lost.
		problem = s.clipboard.Prepare(remote.Offer)
	}
	local, shared := s.read(ctx)
	switch {
	case shared && local.ID != s.state.Offer && local.ID != remote.Offer.ID:
		clip, err := s.client.publish(ctx, local, "")
		if clip.Revision == 0 {
			return err
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "copier:", err)
		}
		return s.save(clip.Revision, local.ID)
	case problem != nil:
		return problem
	case arrived && (!shared || local.ID != remote.Offer.ID):
		if err := s.clipboard.Write(ctx, remote.Offer); err != nil {
			return writeError{err}
		}
	}
	if remote.Revision > s.state.Revision {
		return s.save(remote.Revision, remote.Offer.ID)
	}
	return nil
}

// run waits for a change on either side. changed gets a value for each new desktop copy.
func (s *Syncer) run(ctx context.Context, changed <-chan struct{}) error {
	lock, err := lockFile(s.path + ".lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	remote, err := s.client.latest(ctx)
	for err != nil {
		if err = s.wait(ctx, err); err != nil || ctx.Err() != nil {
			return err
		}
		remote, err = s.client.latest(ctx)
	}
	arrivals := make(chan Clip)
	problems := make(chan error)
	go s.listen(ctx, remote, arrivals, problems)
	clean := time.NewTicker(cleanInterval)
	defer clean.Stop()
	fmt.Fprintf(os.Stderr, "copier: sync is on, board %s\n", s.client.Board)
	pause, logged := s.pause, ""
	for ctx.Err() == nil {
		// A problem with this copy must not keep the next one away, so do not only wait.
		var again <-chan time.Time
		if err = s.step(ctx, remote); tokenRefused(err) {
			return err
		} else if err != nil && ctx.Err() == nil {
			if err.Error() != logged {
				logged = err.Error()
				fmt.Fprintln(os.Stderr, "copier: sync tries again soon:", err)
			}
			if _, refused := errors.AsType[writeError](err); !refused {
				pause = s.pause
			}
			again = time.After(pause)
			pause = min(2*pause, 10*s.pause)
		} else {
			pause, logged = s.pause, ""
		}
		select {
		case <-ctx.Done():
		case <-again:
		case <-changed:
			pause = s.pause
		case remote = <-arrivals:
			pause = s.pause
		case err = <-problems:
			return err
		case <-clean.C:
			cleanState()
		}
	}
	return nil
}

func (s *Syncer) listen(ctx context.Context, last Clip, arrivals chan<- Clip, problems chan<- error) {
	for ctx.Err() == nil {
		clip, err := s.client.next(ctx, last)
		if err != nil {
			if err = s.wait(ctx, err); err != nil {
				problems <- err
				return
			}
			continue
		}
		last = clip
		select {
		case <-ctx.Done():
		case arrivals <- clip:
		}
	}
}

// wait pauses after a problem that can go away. It returns the others.
func (s *Syncer) wait(ctx context.Context, err error) error {
	if tokenRefused(err) {
		return err
	}
	if ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "copier: sync tries again soon:", err)
		sleep(ctx, retryPause)
	}
	return nil
}
