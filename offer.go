package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	maxClip       = 32 << 20 // Clipboard formats together, and copies that go to the relay at once.
	maxOfferBytes = int64(16 << 30)
	maxEntries    = 4096
	maxFormats    = 128
	maxDepth      = 64
	offerLifetime = 24 * time.Hour
)

// Offer says what was copied. The bytes travel apart from it, as chunks.
type Offer struct {
	ID      string  `json:"id"` // From the content, so the same copy has the same ID.
	Device  string  `json:"device"`
	Kind    string  `json:"kind"` // kindFiles or kindFormats.
	Expires int64   `json:"expires"`
	Entries []Entry `json:"entries"` // For formats, the most useful one is first.
}

const (
	kindFiles   = "files"
	kindFormats = "clipboard"
)

// Entry is one file or folder, or one format of a clipboard.
type Entry struct {
	Name string `json:"name"` // A slash path, or a MIME type.
	Size int64  `json:"size"`
	Dir  bool   `json:"dir,omitempty"`
	Exec bool   `json:"exec,omitempty"`
}

var (
	idPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

	errNotShared = errors.New("the desktop clipboard is empty or private")
)

func (o Offer) size() (n int64) {
	for _, e := range o.Entries {
		n += e.Size
	}
	return n
}

func (o Offer) expired() bool { return o.Expires < time.Now().Unix() }

// names lists the formats, or the files and folders at the top level.
func (o Offer) names() []string {
	var names []string
	for _, e := range o.Entries {
		if o.Kind == kindFormats || !strings.Contains(e.Name, "/") {
			names = append(names, e.Name)
		}
	}
	return names
}

// check is the gate for offers from other machines. Names become paths here, so they must be safe.
func (o Offer) check() error {
	if !idPattern.MatchString(o.ID) || !idPattern.MatchString(o.Device) || o.Expires <= 0 {
		return fmt.Errorf("invalid offer")
	}
	if len(o.Entries) == 0 || len(o.Entries) > maxEntries {
		return fmt.Errorf("an offer needs 1 to %d entries", maxEntries)
	}
	seen := map[string]Entry{}
	left := maxOfferBytes
	for _, e := range o.Entries {
		if _, twice := seen[e.Name]; twice || e.Size < 0 || e.Size > left || (e.Dir && e.Size != 0) {
			return fmt.Errorf("invalid entry %q", e.Name)
		}
		seen[e.Name] = e
		left -= e.Size
		switch o.Kind {
		case kindFiles:
			parent := path.Dir(e.Name)
			if !validFileName(e.Name) || (parent != "." && !seen[parent].Dir) {
				return fmt.Errorf("invalid file name %q", e.Name)
			}
		case kindFormats:
			if e.Name == "" || len(e.Name) > 256 || strings.ContainsFunc(e.Name, unicode.IsControl) || e.Dir {
				return fmt.Errorf("invalid format %q", e.Name)
			}
		default:
			return fmt.Errorf("invalid offer kind %q", o.Kind)
		}
	}
	if o.Kind == kindFormats && (len(o.Entries) > maxFormats || o.size() > maxClip) {
		return fmt.Errorf("a clipboard has at most %d formats and 32 MiB", maxFormats)
	}
	return nil
}

func validFileName(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.Count(name, "/") >= maxDepth ||
		strings.ContainsAny(name, "\\\x00\r\n") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(name, "/"), func(part string) bool { return len(part) > 255 })
}

// Source is where an entry of this machine's own offer is on disk.
type Source struct {
	Path string      `json:"path"`
	Stat Fingerprint `json:"stat"`
}

// Fingerprint changes when somebody writes or replaces a file.
type Fingerprint struct{ Dev, Ino, Size, Mtime, Ctime int64 }

// OwnOffer stays on this machine: other machines must not see local paths.
type OwnOffer struct {
	Offer   Offer    `json:"offer"`
	Sources []Source `json:"sources"`
}

func fingerprint(info fs.FileInfo) Fingerprint {
	stat := info.Sys().(*syscall.Stat_t)
	return Fingerprint{int64(stat.Dev), int64(stat.Ino), stat.Size, stat.Mtim.Nano(), stat.Ctim.Nano()}
}

func offerDir(id string) string { return filepath.Join(stateDir(), "offers", id) }

func ownOffer(id string) (own OwnOffer, err error) {
	return own, loadJSON(filepath.Join(offerDir(id), "offer.json"), &own)
}

// newOffer returns the offer for this content. An offer with half its life left is used again.
func newOffer(kind string, content any) (offer Offer, known bool, err error) {
	device, err := deviceID()
	if err != nil {
		return Offer{}, false, err
	}
	b, err := json.Marshal([]any{device, kind, content})
	if err != nil {
		return Offer{}, false, err
	}
	id := digest(b)[:32]
	expires := time.Now().Add(offerLifetime)
	if own, err := ownOffer(id); err == nil && own.Offer.Expires > expires.Add(-offerLifetime/2).Unix() {
		return own.Offer, true, nil
	}
	return Offer{ID: id, Device: device, Kind: kind, Expires: expires.Unix()}, false, nil
}

func (own OwnOffer) save() (Offer, error) {
	if err := own.Offer.check(); err != nil {
		return Offer{}, err
	}
	return own.Offer, saveJSON(filepath.Join(offerDir(own.Offer.ID), "offer.json"), own)
}

// offerFormats keeps the formats on disk: the desktop's clipboard can change before they are read.
func offerFormats(formats map[string][]byte) (Offer, error) {
	size := 0
	for _, data := range formats {
		size += len(data)
	}
	if size == 0 {
		return Offer{}, errNotShared
	}
	if size > maxClip {
		return Offer{}, fmt.Errorf("the copy is larger than 32 MiB; copy it as a file")
	}
	offer, known, err := newOffer(kindFormats, formats)
	if err != nil || known {
		return offer, err
	}
	own := OwnOffer{Offer: offer}
	for i, name := range byPreference(formats) {
		file := filepath.Join(offerDir(offer.ID), fmt.Sprint(i))
		if err := saveBytes(file, formats[name]); err != nil {
			return Offer{}, err
		}
		info, err := os.Stat(file)
		if err != nil {
			return Offer{}, err
		}
		own.Offer.Entries = append(own.Offer.Entries, Entry{Name: name, Size: info.Size()})
		own.Sources = append(own.Sources, Source{file, fingerprint(info)})
	}
	return own.save()
}

// offerFiles looks at names and sizes only. The files are read when another machine wants them.
func offerFiles(paths []string) (Offer, error) {
	var own OwnOffer
	seen := map[string]bool{}
	for _, name := range paths {
		full, err := filepath.Abs(name)
		if err != nil {
			return Offer{}, err
		}
		if seen[full] {
			continue
		}
		seen[full] = true
		if err = own.add(full); err != nil {
			return Offer{}, err
		}
	}
	offer, known, err := newOffer(kindFiles, own)
	if err != nil || known {
		return offer, err
	}
	offer.Entries = own.Offer.Entries
	own.Offer = offer
	return own.save()
}

// add walks one file or folder. A second "a.txt" from another folder becomes "a (2).txt".
func (own *OwnOffer) add(full string) error {
	taken := own.Offer.names()
	base := filepath.Base(full)
	root := base
	for n := 2; slices.Contains(taken, root); n++ {
		ext := filepath.Ext(base)
		root = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(base, ext), n, ext)
	}
	return filepath.WalkDir(full, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return fmt.Errorf("cannot copy %q: it is not a file or folder", file)
		}
		if len(own.Offer.Entries) == maxEntries {
			return fmt.Errorf("more than %d files; copy an archive instead", maxEntries)
		}
		e := Entry{Name: root + filepath.ToSlash(strings.TrimPrefix(file, full)), Dir: d.IsDir()}
		if !e.Dir {
			e.Size, e.Exec = info.Size(), info.Mode()&0o100 != 0
		}
		if !utf8.ValidString(e.Name) {
			return fmt.Errorf("file name is not UTF-8: %q", file)
		}
		own.Offer.Entries = append(own.Offer.Entries, e)
		own.Sources = append(own.Sources, Source{file, fingerprint(info)})
		return nil
	})
}

// readOwnChunk reads from the original file, and fails when that file changed after the copy.
func readOwnChunk(id string, entry int, chunk int64) ([]byte, error) {
	own, err := ownOffer(id)
	if err != nil {
		return nil, fmt.Errorf("this copy is gone from its machine: %w", err)
	}
	length, err := chunkLength(own.Offer, entry, chunk)
	if err != nil {
		return nil, err
	}
	source := own.Sources[entry]
	// NONBLOCK: the file can be a pipe by now, and opening one would wait for a writer.
	f, err := os.OpenFile(source.Path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data := make([]byte, length)
	_, readErr := f.ReadAt(data, chunk*chunkSize)
	// Checked after the read, so it also covers a change during the read.
	if info, err := f.Stat(); err != nil || fingerprint(info) != source.Stat {
		return nil, fmt.Errorf("the file changed after the copy; copy it again")
	}
	if length == 0 {
		return data, nil
	}
	return data, readErr
}
