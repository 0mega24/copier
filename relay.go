package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const maxClip = 32 << 20
const historyLimit = 100
const historyBytes = 128 << 20
const minToken = 16
const maxNote = 500

// longPoll stays below the client's 10 s request timeout.
const longPoll = 5 * time.Second

type Format struct {
	Data []byte `json:"data"`
	Type string `json:"type"`
	Bits int    `json:"bits"`
}
type Packet struct {
	MIME    string            `json:"mime"`
	Data    []byte            `json:"data"`
	Formats map[string]Format `json:"formats,omitempty"`
}

// Data repeats the default format, so it counts only when there is no format list.
func (p Packet) size() int {
	if len(p.Formats) == 0 {
		return len(p.Data)
	}
	n := 0
	for _, f := range p.Formats {
		n += len(f.Data)
	}
	return n
}
func (p Packet) valid() bool {
	if p.MIME == "" || len(p.MIME) > 256 || strings.ContainsAny(p.MIME, "\x00\r\n") || p.size() > maxClip || len(p.Formats) > 128 {
		return false
	}
	for name, f := range p.Formats {
		if name == "" || len(name) > 256 || strings.ContainsAny(name+f.Type, "\x00\r\n") || len(f.Type) > 256 || f.Type == "" || (f.Bits != 8 && f.Bits != 16 && f.Bits != 32) || len(f.Data)%(f.Bits/8) != 0 {
			return false
		}
	}
	if len(p.Formats) > 0 {
		f, ok := p.Formats[p.MIME]
		if !ok || !equalBytes(f.Data, p.Data) {
			return false
		}
	}
	if p.MIME == offerMIME {
		if len(p.Formats) != 0 {
			return false
		}
		if _, err := packetOffer(p); err != nil {
			return false
		}
	}
	return true
}
func (c Clip) packet() Packet  { return Packet{c.MIME, c.Data, c.Formats} }
func (w Write) packet() Packet { return Packet{w.MIME, w.Data, w.Formats} }
func equalPackets(a, b Packet) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return equalBytes(x, y)
}

type Clip struct {
	Epoch    string            `json:"epoch"`
	Revision uint64            `json:"revision"`
	ID       string            `json:"id"`
	Base     uint64            `json:"base"`
	Origin   string            `json:"origin"`
	Note     string            `json:"note,omitempty"`
	MIME     string            `json:"mime"`
	Data     []byte            `json:"data"`
	Formats  map[string]Format `json:"formats,omitempty"`
	Created  time.Time         `json:"created"`
}
type Write struct {
	Epoch   string            `json:"epoch"`
	ID      string            `json:"id"`
	Base    uint64            `json:"base"`
	Origin  string            `json:"origin"`
	Note    string            `json:"note,omitempty"`
	MIME    string            `json:"mime"`
	Data    []byte            `json:"data"`
	Formats map[string]Format `json:"formats,omitempty"`
}
type Board struct {
	Clips []Clip `json:"clips"`
}
type Database struct {
	Epoch  string           `json:"epoch"`
	Boards map[string]Board `json:"boards"`
}
type Relay struct {
	mu                     sync.Mutex
	db                     Database
	path                   string
	grants                 []grant
	chunkBytes, chunkQuota int64
	lastChunkCleanup       time.Time
	changed                chan struct{}
}

// grant is one access token. No boards means every board.
type grant struct {
	hash   [sha256.Size]byte
	boards []string
}

func (g grant) allows(board string) bool {
	return len(g.boards) == 0 || slices.Contains(g.boards, board)
}

// parseGrants reads one "TOKEN [BOARD,BOARD...]" per line.
func parseGrants(text string) ([]grant, error) {
	var grants []grant
	for line := range strings.Lines(text) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) > 2 {
			return nil, fmt.Errorf("token file: want TOKEN [BOARD,BOARD...] on each line")
		}
		if len(fields[0]) < minToken {
			return nil, fmt.Errorf("token file: a token needs at least %d characters (copier token)", minToken)
		}
		g := grant{hash: sha256.Sum256([]byte(fields[0]))}
		if len(fields) == 2 {
			g.boards = strings.Split(fields[1], ",")
			for _, board := range g.boards {
				if !namePattern.MatchString(board) {
					return nil, fmt.Errorf("token file: invalid board name %q", board)
				}
			}
		}
		grants = append(grants, g)
	}
	if len(grants) == 0 {
		return nil, fmt.Errorf("set COPIER_TOKEN or --token-file (copier token makes a token)")
	}
	return grants, nil
}

func newRelay(path, tokens string) (*Relay, error) {
	grants, err := parseGrants(tokens)
	if err != nil {
		return nil, err
	}
	r := &Relay{path: path, grants: grants, db: Database{Boards: map[string]Board{}}, chunkQuota: 20 << 30, changed: make(chan struct{})}
	if err := loadJSON(path, &r.db); err != nil && !errors.Is(err, io.EOF) && !isNotExist(err) {
		return nil, err
	}
	if r.db.Boards == nil {
		r.db.Boards = map[string]Board{}
	}
	if r.db.Epoch == "" {
		r.db.Epoch = newID()
		if err := saveJSON(path, r.db); err != nil {
			return nil, err
		}
	}
	if err := r.cleanChunksLocked(); err != nil {
		return nil, err
	}
	return r, nil
}

func latest(b Board) Clip {
	if len(b.Clips) == 0 {
		return Clip{}
	}
	return b.Clips[len(b.Clips)-1]
}

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
var idPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)

func respond(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// authorize compares with every token, so the time does not tell which one matched.
func (s *Relay) authorize(header string) (grant, bool) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	given := sha256.Sum256([]byte(token))
	var match grant
	found := false
	for _, g := range s.grants {
		if subtle.ConstantTimeCompare(given[:], g.hash[:]) == 1 {
			match, found = g, true
		}
	}
	return match, ok && found
}

// wakeLocked ends every long poll, so its caller looks again.
func (s *Relay) wakeLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// waitLocked releases the lock until something changes or the long poll ends.
func (s *Relay) waitLocked(ctx context.Context) {
	changed := s.changed
	s.mu.Unlock()
	select {
	case <-ctx.Done():
	case <-time.After(longPoll):
	case <-changed:
	}
	s.mu.Lock()
}

func (s *Relay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	access, ok := s.authorize(r.Header.Get("Authorization"))
	if !ok {
		respond(w, 401, map[string]string{"error": "unauthorized"})
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) > 2 && !access.allows(parts[2]) {
		respond(w, 403, map[string]string{"error": "this token has no access to the board"})
		return
	}
	if s.handleChunks(w, r, parts) {
		return
	}
	if len(parts) < 3 || len(parts) > 4 || parts[0] != "v1" || parts[1] != "boards" || !namePattern.MatchString(parts[2]) {
		respond(w, 404, map[string]string{"error": "unknown endpoint"})
		return
	}
	name := parts[2]
	if r.Method == "GET" {
		s.mu.Lock()
		if after, err := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64); err == nil && latest(s.db.Boards[name]).Revision <= after {
			s.waitLocked(r.Context())
		}
		board := s.db.Boards[name]
		epoch := s.db.Epoch
		s.mu.Unlock()
		if len(parts) == 3 {
			current := latest(board)
			current.Epoch = epoch
			respond(w, 200, current)
			return
		}
		if parts[3] == "history" {
			respond(w, 200, board.Clips)
			return
		}
		rev, err := strconv.ParseUint(parts[3], 10, 64)
		if err == nil {
			for _, c := range board.Clips {
				if c.Revision == rev {
					respond(w, 200, c)
					return
				}
			}
		}
		respond(w, 404, map[string]string{"error": "revision not retained"})
		return
	}
	if r.Method != "PUT" || len(parts) != 3 {
		respond(w, 405, map[string]string{"error": "method not allowed"})
		return
	}
	var req Write
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 46<<20))
	dec.DisallowUnknownFields()
	err := dec.Decode(&req)
	if err == nil {
		var extra any
		if dec.Decode(&extra) != io.EOF {
			err = fmt.Errorf("trailing JSON")
		}
	}
	if err != nil || req.MIME == localOnlyMIME || !idPattern.MatchString(req.ID) || !req.packet().valid() || len(req.Origin) > 128 || len(req.Note) > maxNote || strings.ContainsFunc(req.Note, unicode.IsControl) {
		respond(w, 400, map[string]string{"error": "invalid write (maximum bundle 32 MiB, 128 formats)"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	board := s.db.Boards[name]
	if req.Epoch != s.db.Epoch {
		current := latest(board)
		current.Epoch = s.db.Epoch
		respond(w, 409, current)
		return
	}
	// Check idempotency before the base revision: a committed retry has an old base.
	for _, c := range board.Clips {
		if c.ID == req.ID {
			if c.Base != req.Base || c.Origin != req.Origin || c.Note != req.Note || !equalPackets(c.packet(), req.packet()) {
				respond(w, 422, map[string]string{"error": "request ID reused with different content"})
				return
			}
			respond(w, 200, c)
			return
		}
	}
	current := latest(board)
	if current.Revision != req.Base {
		respond(w, 409, current)
		return
	}
	if current.Revision == ^uint64(0) {
		respond(w, 507, map[string]string{"error": "revision exhausted"})
		return
	}
	if _, ok := s.db.Boards[name]; !ok && len(s.db.Boards) >= 32 {
		respond(w, 507, map[string]string{"error": "board limit reached"})
		return
	}
	c := Clip{Epoch: s.db.Epoch, Revision: current.Revision + 1, ID: req.ID, Base: req.Base, Origin: req.Origin, Note: req.Note, MIME: req.MIME, Data: req.Data, Formats: req.Formats, Created: time.Now().UTC()}
	clips := append(append([]Clip(nil), board.Clips...), c)
	size := 0
	start := len(clips)
	for start > 0 && len(clips)-start < historyLimit {
		n := clips[start-1].packet().size()
		if size+n > historyBytes {
			break
		}
		size += n
		start--
	}
	next := Database{Epoch: s.db.Epoch, Boards: make(map[string]Board, len(s.db.Boards)+1)}
	for k, v := range s.db.Boards {
		next.Boards[k] = v
	}
	next.Boards[name] = Board{Clips: clips[start:]}
	if err := saveJSON(s.path, next); err != nil {
		respond(w, 500, map[string]string{"error": "could not persist clipboard"})
		return
	}
	s.db = next
	s.wakeLocked()
	respond(w, 201, c)
}
