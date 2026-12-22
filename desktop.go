package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// offerMIME marks a clipboard that copier owns; its content is the offer. The name has no
	// "json" in it: wl-paste would take it for text then, and paste it instead of the real copy.
	offerMIME = "application/vnd.copier.offer"

	// privateMIME is what password managers put on the clipboard to keep a copy out of managers.
	privateMIME = "x-kde-passwordManagerHint"

	readTimeout = 8 * time.Second
)

// display is the clipboard of one running desktop. wayland.go and x11.go implement it.
type display interface {
	// types lists the formats of the current copy. serial changes with every new copy.
	types(ctx context.Context) (names []string, serial int, err error)
	read(name string, limit int) ([]byte, error)
	// own offers a copy, reports ready, and returns when another program copies something.
	own(ctx context.Context, names []string, data func(name string) ([]byte, error), ready func()) error
	// watch calls changed for the current copy and every new one, until the desktop ends.
	watch(ctx context.Context, changed func()) error
	close()
}

func openDisplay(selection string) (display, error) {
	if selection != "clipboard" && selection != "primary" {
		return nil, fmt.Errorf("the selection is clipboard or primary")
	}
	hasX11 := os.Getenv("DISPLAY") != ""
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		d, err := openWayland(selection == "primary")
		// GNOME has no data-control. Its Xwayland gives X11 programs the same clipboard.
		if err == nil {
			return d, nil
		}
		if !errors.Is(err, errNoDataControl) || !hasX11 {
			return nil, err
		}
	}
	if hasX11 {
		return openX11(selection)
	}
	return nil, fmt.Errorf("no desktop here: WAYLAND_DISPLAY and DISPLAY are not set")
}

// Desktop is the clipboard of this machine's desktop.
type Desktop struct {
	client    *Client
	selection string
	mountDir  string
}

// Read returns the current copy as an offer. A private copy needs allowPrivate.
func (d Desktop) read(ctx context.Context, allowPrivate bool) (Offer, error) {
	screen, err := openDisplay(d.selection)
	if err != nil {
		return Offer{}, err
	}
	defer screen.close()
	names, serial, err := screen.types(ctx)
	if err != nil {
		return Offer{}, err
	}
	if slices.Contains(names, privateMIME) && !allowPrivate {
		return Offer{}, errNotShared
	}
	if slices.Contains(names, offerMIME) {
		// Do not read the other formats: that would download a copy from another machine.
		b, err := screen.read(offerMIME, maxManifest)
		if err != nil {
			return Offer{}, err
		}
		var offer Offer
		return offer, errors.Join(json.Unmarshal(b, &offer), offer.check())
	}
	formats := map[string][]byte{}
	left := maxClip
	for _, name := range worthCopying(names) {
		b, err := screen.read(name, left)
		if errors.Is(err, errOtherType) {
			continue
		}
		if err != nil {
			return Offer{}, fmt.Errorf("could not read %s from the clipboard: %w", name, err)
		}
		formats[name] = b
		left -= len(b)
	}
	if _, now, err := screen.types(ctx); err != nil || now != serial {
		return Offer{}, errors.Join(err, fmt.Errorf("the clipboard changed during the read"))
	}
	if paths, err := copiedFiles(formats); err != nil || len(paths) > 0 {
		if err != nil {
			return Offer{}, err
		}
		return offerFiles(paths)
	}
	return offerFormats(formats)
}

func (d Desktop) Read(ctx context.Context) (Offer, error) { return d.read(ctx, false) }

func (d Desktop) Prepare(offer Offer) error {
	if offer.Kind != kindFiles {
		return nil
	}
	_, err := d.client.localPaths(offer, d.mountDir)
	return err
}

// Owner is the background process that answers other programs when they paste.
type Owner struct {
	Config    Config   `json:"config"`
	Selection string   `json:"selection"`
	Offer     Offer    `json:"offer"`
	Paths     []string `json:"paths,omitempty"`
	Private   bool     `json:"private,omitempty"`
}

func (d Desktop) Write(_ context.Context, offer Offer) error { return d.write(offer, false) }

func (d Desktop) write(offer Offer, private bool) (err error) {
	owner := Owner{Config: d.client.Config, Selection: d.selection, Offer: offer, Private: private}
	if offer.Kind == kindFiles {
		if owner.Paths, err = d.client.localPaths(offer, d.mountDir); err != nil {
			return err
		}
	}
	return d.client.background("own", owner)
}

func (o Owner) run(ctx context.Context, ready func()) error {
	screen, err := openDisplay(o.Selection)
	if err != nil {
		return err
	}
	defer screen.close()
	c, err := newClient(o.Config)
	if err != nil {
		c = &Client{Config: o.Config} // Enough for a copy of this machine.
	}
	manifest, err := json.Marshal(o.Offer)
	if err != nil {
		return err
	}
	// Two kinds of formats: small ones that are here already, and entries of the offer.
	formats := map[string][]byte{offerMIME: manifest}
	if o.Private {
		formats[privateMIME] = []byte("secret")
	}
	entries := map[string]int{}
	if o.Offer.Kind == kindFiles {
		addFileFormats(formats, o.Paths)
	} else {
		for i, e := range o.Offer.Entries {
			entries[e.Name] = i
		}
		if first := o.Offer.Entries[0].Name; strings.HasPrefix(first, "text/plain") {
			// Programs ask for text by several names.
			for _, name := range []string{"text/plain;charset=utf-8", "UTF8_STRING", "text/plain", "STRING"} {
				if _, ok := entries[name]; !ok {
					entries[name] = 0
				}
			}
		}
	}
	names := byPreference(entries)
	names = append(names, byPreference(formats)...)
	return screen.own(ctx, names, func(name string) ([]byte, error) {
		if data, ok := formats[name]; ok {
			return data, nil
		}
		entry, ok := entries[name]
		if !ok {
			return nil, fmt.Errorf("a program asked for unknown format %q", name)
		}
		var data bytes.Buffer
		err := c.write(ctx, &data, o.Offer, entry)
		return data.Bytes(), err
	}, ready)
}

var preferred = []string{"text/plain;charset=utf-8", "UTF8_STRING", "text/plain", "image/png", "text/html", "text/uri-list"}

// byPreference puts useful formats first and copier's own last: some programs take the first one.
func byPreference[V any](formats map[string]V) []string {
	rank := func(name string) int {
		if i := slices.Index(preferred, name); i >= 0 {
			return i
		}
		if name == offerMIME || name == privateMIME {
			return len(preferred) + 1
		}
		return len(preferred)
	}
	names := make([]string, 0, len(formats))
	for name := range formats {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if n := rank(a) - rank(b); n != 0 {
			return n
		}
		return strings.Compare(a, b)
	})
	return names
}

var rawImage = regexp.MustCompile(`(?i)^image/.*(bmp|tiff|ico|win-bitmap|portable)`)

// worthCopying leaves out raw versions of a picture that is also there as PNG. They can be 30
// times larger. It also leaves out the entries of X11 that are not data.
func worthCopying(names []string) []string {
	hasPNG := slices.Contains(names, "image/png")
	var keep []string
	for _, name := range names {
		switch name {
		case "TARGETS", "TIMESTAMP", "MULTIPLE", "SAVE_TARGETS", "DELETE", "COMPOUND_TEXT", "TEXT", privateMIME:
			continue
		}
		if hasPNG && rawImage.MatchString(name) || slices.Contains(keep, name) {
			continue
		}
		keep = append(keep, name)
	}
	return keep
}

// addFileFormats adds the formats of the GNOME, KDE and other file managers.
func addFileFormats(formats map[string][]byte, paths []string) {
	var uris []string
	for _, name := range paths {
		uris = append(uris, (&url.URL{Scheme: "file", Path: name}).String())
	}
	list := []byte(strings.Join(uris, "\r\n") + "\r\n")
	formats["text/uri-list"] = list
	formats["application/x-kde4-urilist"] = list
	formats["application/x-kde-cutselection"] = []byte("0") // 0 is a copy, 1 is a cut.
	formats["x-special/gnome-copied-files"] = []byte("copy\n" + strings.Join(uris, "\n"))
}

// copiedFiles returns the files that a file manager copied. Text that looks like a path is only
// text: it must never give access to the file.
func copiedFiles(formats map[string][]byte) ([]string, error) {
	text, fromFileManager := formats["x-special/gnome-copied-files"]
	if fromFileManager {
		_, text, _ = bytes.Cut(text, []byte("\n")) // The first line is "copy" or "cut".
	} else {
		text = formats["text/uri-list"]
	}
	var paths []string
	for line := range strings.Lines(string(text)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		u, err := url.Parse(line)
		if err == nil && u.Scheme != "file" && !fromFileManager {
			return nil, nil // Browsers use the same format for links.
		}
		if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") ||
			u.RawQuery != "" || u.Fragment != "" || !filepath.IsAbs(u.Path) || strings.Contains(u.Path, "\x00") {
			return nil, fmt.Errorf("the clipboard has a file that is not on this machine")
		}
		paths = append(paths, filepath.Clean(u.Path))
	}
	return paths, nil
}
