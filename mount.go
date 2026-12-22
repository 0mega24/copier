package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
)

// Mount shows the files of another machine in a folder. A file downloads when a program reads it.
type Mount struct {
	Config Config `json:"config"`
	Offer  Offer  `json:"offer"`
	Path   string `json:"path"`
}

// node is a file or folder of the mounted offer. The root has entry -1.
type node struct {
	fs.Inode
	client *Client
	offer  Offer
	entry  int
}

func (n *node) OnAdd(ctx context.Context) {
	if n.entry != -1 {
		return
	}
	nodes := map[string]*fs.Inode{".": &n.Inode}
	for i, e := range n.offer.Entries {
		mode := uint32(syscall.S_IFREG)
		if e.Dir {
			mode = syscall.S_IFDIR
		}
		child := n.NewPersistentInode(ctx, &node{client: n.client, offer: n.offer, entry: i}, fs.StableAttr{Mode: mode})
		nodes[path.Dir(e.Name)].AddChild(path.Base(e.Name), child, false)
		nodes[e.Name] = child
	}
}

func (n *node) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Uid, out.Gid = uint32(os.Getuid()), uint32(os.Getgid())
	out.Mode = 0o500
	if n.entry >= 0 && !n.offer.Entries[n.entry].Dir {
		e := n.offer.Entries[n.entry]
		if !e.Exec {
			out.Mode = 0o400
		}
		out.Size = uint64(e.Size)
		out.Blocks = (out.Size + 511) / 512
	}
	return 0
}

func (n *node) Open(context.Context, uint32) (fs.FileHandle, uint32, syscall.Errno) {
	return nil, fuse.FOPEN_KEEP_CACHE, 0
}

func (n *node) Read(ctx context.Context, _ fs.FileHandle, dest []byte, offset int64) (fuse.ReadResult, syscall.Errno) {
	size := n.offer.Entries[n.entry].Size
	read := 0
	for read < len(dest) && offset < size {
		data, err := n.client.readChunk(ctx, n.offer, n.entry, offset/chunkSize)
		if err != nil {
			log.Println("could not read a copied file:", err)
			return nil, syscall.EIO
		}
		count := copy(dest[read:], data[offset%chunkSize:])
		read += count
		offset += int64(count)
	}
	return fuse.ReadResultData(dest[:read]), 0
}

func (m Mount) mount(c *Client) (*fuse.Server, error) {
	root := &node{client: c, offer: m.Offer, entry: -1}
	return fs.Mount(m.Path, root, &fs.Options{MountOptions: fuse.MountOptions{
		FsName: "copier", Name: "copier", Options: []string{"ro"}, DisableXAttrs: true,
		Logger: log.New(io.Discard, "", 0),
	}})
}

// run serves the mount until its offer expires.
func (m Mount) run(ctx context.Context, ready func()) error {
	c, err := newClient(m.Config)
	if err != nil {
		return err
	}
	lock, err := lockFile(filepath.Join(stateDir(), "mounts", digest([]byte(m.Path))[:20]+".lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	server, err := m.mount(c)
	if err != nil {
		return fmt.Errorf("mounting needs /dev/fuse and fusermount3; use paste --files instead: %w", err)
	}
	defer os.Remove(m.Path) // It is empty after the unmount. Remove does not delete a used mount.
	ready()
	gone := make(chan struct{})
	go func() { server.Wait(); close(gone) }()
	timer := time.NewTimer(time.Until(time.Unix(m.Offer.Expires, 0)))
	defer timer.Stop()
	for {
		select {
		case <-gone:
			return nil
		case <-ctx.Done():
			return server.Unmount()
		case <-timer.C:
			if server.Unmount() == nil {
				return nil
			}
			timer.Reset(time.Minute) // A program still has a file open.
		}
	}
}

func isMounted(path string) bool {
	var stat unix.Statfs_t
	return unix.Statfs(path, &stat) == nil && stat.Type == unix.FUSE_SUPER_MAGIC
}

// localPaths gives paths that programs on this machine can open: the original files, or a mount.
func (c *Client) localPaths(o Offer, base string) ([]string, error) {
	device, err := deviceID()
	if err != nil {
		return nil, err
	}
	if device == o.Device {
		return ownPaths(o)
	}
	if base == "" {
		base = filepath.Join(stateDir(), "received")
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return nil, err
	}
	target := filepath.Join(base, c.namespace()+"-"+o.ID)
	if !isMounted(target) {
		if err = os.MkdirAll(target, 0o700); err != nil {
			return nil, err
		}
		// Another copier process can mount it first. Then the result counts, not the error.
		if err = c.background("mount", Mount{c.Config, o, target}); err != nil && !isMounted(target) {
			return nil, err
		}
	}
	var paths []string
	for _, name := range o.names() {
		paths = append(paths, filepath.Join(target, name))
	}
	return paths, nil
}

func ownPaths(o Offer) ([]string, error) {
	own, err := ownOffer(o.ID)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, name := range own.Offer.names() {
		for i, e := range own.Offer.Entries {
			if e.Name == name {
				paths = append(paths, own.Sources[i].Path)
			}
		}
	}
	return paths, nil
}
