package main

import (
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	maxFileEntries = 4096
	maxFileDepth   = 64
)

// Only native file targets trigger filesystem reads. Plain text that happens
// to contain a filename or URL never grants permission to read that file.
func clipboardFilePaths(p Packet) ([]string, error) {
	var raw []byte
	found := false
	gnome := false
	explicitFiles := false
	for _, name := range []string{"x-special/gnome-copied-files", "x-special/nautilus-clipboard", "text/uri-list", "application/x-kde4-urilist"} {
		if f, ok := p.Formats[name]; ok {
			raw = f.Data
			found = true
			gnome = strings.HasPrefix(name, "x-special/")
			explicitFiles = name != "text/uri-list"
			break
		}
		if p.MIME == name {
			raw = p.Data
			found = true
			gnome = strings.HasPrefix(name, "x-special/")
			explicitFiles = name != "text/uri-list"
			break
		}
	}
	if !found {
		return nil, nil
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("file clipboard is not UTF-8")
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if gnome {
		if len(lines) > 0 && lines[0] == "x-special/nautilus-clipboard" {
			lines = lines[1:]
		}
		if len(lines) == 0 || (lines[0] != "copy" && lines[0] != "cut") {
			return nil, fmt.Errorf("invalid file-manager copy/cut header")
		}
		lines = lines[1:]
	}
	if !explicitFiles {
		// Browsers can advertise URI lists for copied hyperlinks, too. Preserve
		// such clipboards normally; only lists containing file: URLs are files.
		hasFile := false
		for _, line := range lines {
			if u, err := url.Parse(line); err == nil && u.Scheme == "file" {
				hasFile = true
				break
			}
		}
		if !hasFile {
			return nil, nil
		}
	}
	var paths []string
	seen := map[string]bool{}
	for _, line := range lines {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		u, err := url.Parse(line)
		if err != nil || u == nil || u.Scheme != "file" || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || !filepath.IsAbs(u.Path) || strings.ContainsRune(u.Path, 0) {
			return nil, fmt.Errorf("file clipboard contains an unsupported non-local URI")
		}
		value := filepath.Clean(u.Path)
		if !seen[value] {
			paths = append(paths, value)
			seen[value] = true
		}
		if len(paths) > maxFileEntries {
			return nil, fmt.Errorf("too many copied files")
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("file clipboard has no local paths")
	}
	return paths, nil
}

func validFileName(name string) bool {
	if name == "" || !utf8.ValidString(name) || strings.ContainsAny(name, "\\\x00\r\n") || strings.HasPrefix(name, "/") {
		return false
	}
	clean := strings.TrimSuffix(name, "/")
	if clean == "" || path.Clean(clean) != clean || strings.Count(clean, "/") >= maxFileDepth {
		return false
	}
	for part := range strings.SplitSeq(clean, "/") {
		if part == "." || part == ".." || part == "" || len(part) > 255 {
			return false
		}
	}
	return true
}

func nativeFilePacket(paths []string) Packet {
	var uris []string
	for _, name := range paths {
		uris = append(uris, (&url.URL{Scheme: "file", Path: name}).String())
	}
	list := []byte(strings.Join(uris, "\r\n") + "\r\n")
	gnome := []byte("copy\n" + strings.Join(uris, "\n"))
	formats := map[string]Format{
		"text/uri-list":                  {Data: list, Type: "text/uri-list", Bits: 8},
		"x-special/gnome-copied-files":   {Data: gnome, Type: "x-special/gnome-copied-files", Bits: 8},
		"application/x-kde4-urilist":     {Data: list, Type: "application/x-kde4-urilist", Bits: 8},
		"application/x-kde-cutselection": {Data: []byte("0"), Type: "application/x-kde-cutselection", Bits: 8},
	}
	return Packet{MIME: "text/uri-list", Data: list, Formats: formats}
}

func receivedDir() string { return filepath.Join(stateDir(), "received") }
