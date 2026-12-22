package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// maxEager bounds the requests that one copy makes before it returns.
	maxEager     = 256
	chunkTimeout = 2 * time.Minute
)

func chunkURL(offer string, entry int, chunk int64) string {
	return fmt.Sprintf("/chunks/%s/%d/%d", offer, entry, chunk)
}

// readChunk reads from the original file on the machine of the copy, else from the cache or the relay.
func (c *Client) readChunk(ctx context.Context, o Offer, entry int, chunk int64) ([]byte, error) {
	device, err := deviceID()
	if err != nil {
		return nil, err
	}
	if device == o.Device {
		return readOwnChunk(o.ID, entry, chunk)
	}
	length, err := chunkLength(o, entry, chunk)
	if err != nil {
		return nil, err
	}
	cache := filepath.Join(stateDir(), "chunks", c.namespace(), o.ID, fmt.Sprintf("%d-%d", entry, chunk))
	if data, err := os.ReadFile(cache); err == nil && int64(len(data)) == length {
		return data, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	for {
		data, err := c.call(ctx, chunkTimeout, "GET", chunkURL(o.ID, entry, chunk), nil)
		if err != nil {
			return nil, err
		}
		if data == nil {
			continue // The source machine did not send it yet.
		}
		if int64(len(data)) != length {
			return nil, fmt.Errorf("the relay sent a chunk of the wrong size")
		}
		return data, saveBytes(cache, data)
	}
}

// write sends one file or format to w.
func (c *Client) write(ctx context.Context, w io.Writer, o Offer, entry int) error {
	for chunk := range chunkCount(o.Entries[entry]) {
		data, err := c.readChunk(ctx, o, entry, chunk)
		if err != nil {
			return err
		}
		if _, err = w.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) uploadChunk(ctx context.Context, offer string, entry int, chunk int64) error {
	data, err := readOwnChunk(offer, entry, chunk)
	if err != nil {
		// Without this answer the reader waits until its timeout.
		_, failErr := c.call(ctx, chunkTimeout, "DELETE", chunkURL(offer, entry, chunk), nil)
		return errors.Join(err, failErr)
	}
	_, err = c.call(ctx, chunkTimeout, "PUT", chunkURL(offer, entry, chunk), data)
	return err
}

func (c *Client) upload(ctx context.Context, o Offer) error {
	for i, e := range o.Entries {
		if e.Dir {
			continue
		}
		for chunk := range chunkCount(e) {
			if err := c.uploadChunk(ctx, o.ID, i, chunk); err != nil {
				return err
			}
		}
	}
	return nil
}

// runAgent sends chunks of this machine's large copies when a reader asks. It ends when none of
// the copies can be read any more.
func (c *Client) runAgent(ctx context.Context, ready func()) error {
	device, err := deviceID()
	if err != nil {
		return err
	}
	lock, err := lockFile(filepath.Join(stateDir(), "agent-"+c.namespace()+".lock"))
	if errors.Is(err, unix.EWOULDBLOCK) {
		ready() // The other agent does the work.
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	ready()
	for ctx.Err() == nil {
		cleanState()
		if offers, _ := filepath.Glob(offerDir("*")); len(offers) == 0 {
			return nil
		}
		var jobs []Job
		err := c.json(ctx, "GET", "/jobs?device="+device, nil, &jobs)
		for _, job := range jobs {
			err = errors.Join(err, c.uploadChunk(ctx, job.Offer, job.Entry, job.Chunk))
		}
		if tokenRefused(err) {
			return err // This frees the lock for an agent with the new token.
		}
		if err != nil && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, "copier agent:", err)
			sleep(ctx, 2*time.Second)
		}
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// download puts the files in a new directory. It appears complete or not at all.
func (c *Client) download(ctx context.Context, o Offer, destination string) error {
	if o.Kind != kindFiles {
		return fmt.Errorf("the copy has no files; paste it without --files")
	}
	parent := filepath.Dir(filepath.Clean(destination))
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(parent, ".copier-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	for i, e := range o.Entries {
		name := filepath.Join(temp, filepath.FromSlash(e.Name))
		if e.Dir {
			err = os.Mkdir(name, 0o700)
		} else {
			err = c.downloadFile(ctx, o, i, name)
		}
		if err != nil {
			return err
		}
	}
	// NOREPLACE: a directory that somebody made in the meantime stays as it is.
	err = unix.Renameat2(unix.AT_FDCWD, temp, unix.AT_FDCWD, destination, unix.RENAME_NOREPLACE)
	if err != nil {
		return &os.PathError{Op: "create", Path: destination, Err: err}
	}
	return nil
}

func (c *Client) downloadFile(ctx context.Context, o Offer, entry int, name string) error {
	mode := os.FileMode(0o600)
	if o.Entries[entry].Exec {
		mode = 0o700
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	return errors.Join(c.write(ctx, f, o, entry), f.Sync(), f.Close())
}
