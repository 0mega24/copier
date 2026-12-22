package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	historyLimit = 100
	maxBoards    = 32
	minToken     = 16
	maxNote      = 500
	maxManifest  = 2 << 20
	hashHeader   = "X-Chunk-SHA256"

	// longPoll stays below the client's request timeout.
	longPoll = 5 * time.Second
)

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Clip is one copy on a board. A client sends ID, Origin, Note and Offer; the relay adds the rest.
type Clip struct {
	ID       string    `json:"id"`
	Origin   string    `json:"origin"`
	Note     string    `json:"note,omitempty"`
	Offer    Offer     `json:"offer"`
	Epoch    string    `json:"epoch,omitempty"` // Names the database: revisions start again in a new one.
	Revision uint64    `json:"revision"`
	Created  time.Time `json:"created"`
}

// check is for clips from the relay. An empty board has revision 0 and no offer.
func (c Clip) check() error {
	if c.Revision == 0 {
		return nil
	}
	return c.Offer.check()
}

type Database struct {
	Epoch  string            `json:"epoch"`
	Boards map[string][]Clip `json:"boards"`
}

type Relay struct {
	path   string
	grants []grant
	quota  int64

	mu      sync.Mutex
	db      Database
	stored  int64 // Bytes of all chunks on disk.
	jobs    map[Job]*jobState
	changed chan struct{}
	mux     http.ServeMux
}

type APIError struct {
	Status  int    `json:"-"`
	Message string `json:"error"`
}

func (e *APIError) Error() string { return fmt.Sprintf("relay: %s (HTTP %d)", e.Message, e.Status) }

// tokenRefused tells a problem that only the user can solve from one that goes away.
func tokenRefused(err error) bool {
	var api *APIError
	return errors.As(err, &api) && (api.Status == 401 || api.Status == 403)
}

// grant is one access token. No boards means every board.
type grant struct {
	hash   [sha256.Size]byte
	boards []string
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

func newRelay(path, tokens string, quota int64) (*Relay, error) {
	grants, err := parseGrants(tokens)
	if err != nil {
		return nil, err
	}
	s := &Relay{path: path, grants: grants, quota: quota, jobs: map[Job]*jobState{}, changed: make(chan struct{})}
	if err = loadJSON(path, &s.db); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s.db.Epoch == "" {
		s.db = Database{Epoch: newID(), Boards: map[string][]Clip{}}
		if err = saveJSON(path, s.db); err != nil {
			return nil, err
		}
	}
	s.handle("GET /v1/boards/{board}", s.getLatest)
	s.handle("PUT /v1/boards/{board}", s.putClip)
	s.handle("GET /v1/boards/{board}/history", s.getHistory)
	s.handle("GET /v1/boards/{board}/jobs", s.getJobs)
	s.handle("GET /v1/boards/{board}/chunks/{offer}/{entry}/{chunk}", s.getChunk)
	s.handle("PUT /v1/boards/{board}/chunks/{offer}/{entry}/{chunk}", s.putChunk)
	s.handle("DELETE /v1/boards/{board}/chunks/{offer}/{entry}/{chunk}", s.failChunk)
	return s, s.clean()
}

func (s *Relay) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// handle checks the token and writes the result: bytes as they are, nil as 202, the rest as JSON.
func (s *Relay) handle(pattern string, handler func(*http.Request, string) (any, error)) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		board := r.PathValue("board")
		value, err := any(nil), s.authorize(r.Header.Get("Authorization"), board)
		if err == nil {
			value, err = handler(r, board)
		}
		w.Header().Set("Cache-Control", "no-store")
		if data, ok := value.([]byte); ok && err == nil {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set(hashHeader, digest(data))
			_, _ = w.Write(data)
			return
		}
		status := http.StatusOK
		var api *APIError
		switch {
		case errors.As(err, &api):
			status, value = api.Status, api
		case err != nil:
			fmt.Fprintln(os.Stderr, "copier: relay:", err)
			status, value = 500, &APIError{Message: "the relay could not save or read its files"}
		case value == nil:
			status = http.StatusAccepted
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(value)
	})
}

// authorize compares with every token, so the time does not tell which one matched.
func (s *Relay) authorize(header, board string) error {
	token, ok := strings.CutPrefix(header, "Bearer ")
	given := sha256.Sum256([]byte(token))
	var match *grant
	for i := range s.grants {
		if subtle.ConstantTimeCompare(given[:], s.grants[i].hash[:]) == 1 {
			match = &s.grants[i]
		}
	}
	switch {
	case !ok || match == nil:
		return &APIError{401, "wrong token"}
	case !namePattern.MatchString(board):
		return &APIError{404, "invalid board name"}
	case len(match.boards) > 0 && !slices.Contains(match.boards, board):
		return &APIError{403, "this token has no access to the board"}
	}
	return nil
}

func readBody(r *http.Request, limit int64) ([]byte, error) {
	b, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, limit))
	if err != nil {
		return nil, &APIError{400, "the request is too large or incomplete"}
	}
	return b, nil
}

// wake ends every long poll, so that it looks again. The caller holds the lock.
func (s *Relay) wake() {
	close(s.changed)
	s.changed = make(chan struct{})
}

// waitFor returns when ready is true or the long poll ends. The caller holds the lock, and ready
// runs with the lock.
func (s *Relay) waitFor(ctx context.Context, ready func() bool) {
	ctx, cancel := context.WithTimeout(ctx, longPoll)
	defer cancel()
	for !ready() && ctx.Err() == nil {
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-changed:
		}
		s.mu.Lock()
	}
}

// latest is the newest copy. An empty board gives revision 0, with the epoch.
func (s *Relay) latest(board string) Clip {
	clips := s.db.Boards[board]
	if len(clips) == 0 {
		return Clip{Epoch: s.db.Epoch}
	}
	return clips[len(clips)-1]
}

// getLatest with ?after=REVISION waits for a newer copy. With &epoch= it returns at once when the
// relay has another database than the client knows.
func (s *Relay) getLatest(r *http.Request, board string) (any, error) {
	query := r.URL.Query()
	s.mu.Lock()
	defer s.mu.Unlock()
	if after, err := strconv.ParseUint(query.Get("after"), 10, 64); err == nil {
		sameDatabase := query.Get("epoch") == "" || query.Get("epoch") == s.db.Epoch
		s.waitFor(r.Context(), func() bool { return !sameDatabase || s.latest(board).Revision > after })
	}
	return s.latest(board), nil
}

func (s *Relay) getHistory(_ *http.Request, board string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Clip{}, s.db.Boards[board]...), nil
}

func (s *Relay) putClip(r *http.Request, board string) (any, error) {
	body, err := readBody(r, maxManifest)
	if err != nil {
		return nil, err
	}
	var clip Clip
	if err = json.Unmarshal(body, &clip); err != nil {
		return nil, &APIError{400, "invalid copy"}
	}
	if err = clip.Offer.check(); err != nil {
		return nil, &APIError{400, err.Error()}
	}
	if !idPattern.MatchString(clip.ID) || len(clip.Origin) > 128 || checkNote(clip.Note) != nil {
		return nil, &APIError{400, "invalid copy"}
	}
	// An hour more, because the clocks of two machines differ.
	if clip.Offer.Expires > time.Now().Add(offerLifetime+time.Hour).Unix() {
		return nil, &APIError{400, "the copy expires too late; is the clock of this machine right?"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	clips := s.db.Boards[board]
	for _, old := range clips {
		if old.ID == clip.ID { // The client did not get the first answer and asks again.
			return old, nil
		}
	}
	if clips == nil && len(s.db.Boards) >= maxBoards {
		return nil, &APIError{507, "the relay has too many boards"}
	}
	clip.Epoch, clip.Created = s.db.Epoch, time.Now().UTC()
	clip.Revision = s.latest(board).Revision + 1
	if err = saveJSON(filepath.Join(s.transferDir(board, clip.Offer.ID), "offer.json"), clip.Offer); err != nil {
		return nil, err
	}
	next := Database{Epoch: s.db.Epoch, Boards: maps.Clone(s.db.Boards)}
	next.Boards[board] = append(slices.Clone(clips[max(0, len(clips)-historyLimit+1):]), clip)
	if err = saveJSON(s.path, next); err != nil {
		return nil, err
	}
	s.db = next
	s.wake()
	return clip, nil
}

func checkNote(note string) error {
	if len(note) > maxNote || strings.ContainsFunc(note, unicode.IsControl) {
		return fmt.Errorf("a note is one line of at most %d bytes", maxNote)
	}
	return nil
}
