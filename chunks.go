package main

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

const chunkSize = int64(1 << 20)

// Job asks the source machine for one chunk.
type Job struct {
	Board string `json:"-"`
	Offer string `json:"offer"`
	Entry int    `json:"entry"`
	Chunk int64  `json:"chunk"`
}

type jobState struct {
	device string
	failed bool
}

// chunkLength fails for a chunk that is not part of the offer.
func chunkLength(o Offer, entry int, chunk int64) (int64, error) {
	if entry < 0 || entry >= len(o.Entries) || o.Entries[entry].Dir || chunk < 0 || chunk >= chunkCount(o.Entries[entry]) {
		return 0, fmt.Errorf("the copy has no such chunk")
	}
	return min(o.Entries[entry].Size-chunk*chunkSize, chunkSize), nil
}

// chunkCount is at least 1: an empty file has one empty chunk.
func chunkCount(e Entry) int64 { return max(1, (e.Size+chunkSize-1)/chunkSize) }

func (s *Relay) transferDir(board, offer string) string {
	return filepath.Join(s.path+".chunks", board, offer)
}

func (s *Relay) chunkPath(j Job) string {
	return filepath.Join(s.transferDir(j.Board, j.Offer), fmt.Sprintf("%d-%d", j.Entry, j.Chunk))
}

// transfer finds the chunk that a request names. The offer is on disk apart from the history, so
// a download goes on when many new copies push its copy out of the history.
func (s *Relay) transfer(r *http.Request, board string) (job Job, offer Offer, length int64, err error) {
	job = Job{Board: board, Offer: r.PathValue("offer")}
	var err1, err2 error
	job.Entry, err1 = strconv.Atoi(r.PathValue("entry"))
	job.Chunk, err2 = strconv.ParseInt(r.PathValue("chunk"), 10, 64)
	if err1 != nil || err2 != nil || !idPattern.MatchString(job.Offer) {
		return job, offer, 0, &APIError{400, "invalid chunk address"}
	}
	if loadJSON(filepath.Join(s.transferDir(board, job.Offer), "offer.json"), &offer) != nil {
		return job, offer, 0, &APIError{404, "the relay does not have this copy"}
	}
	if offer.expired() {
		return job, offer, 0, &APIError{410, "the copy is older than a day; copy it again"}
	}
	if length, err = chunkLength(offer, job.Entry, job.Chunk); err != nil {
		return job, offer, 0, &APIError{400, err.Error()}
	}
	return job, offer, length, nil
}

func (s *Relay) hasChunk(j Job) bool {
	_, err := os.Stat(s.chunkPath(j))
	return err == nil
}

// getChunk returns the chunk, or nothing when the source did not send it in time.
func (s *Relay) getChunk(r *http.Request, board string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, offer, _, err := s.transfer(r, board)
	if err != nil {
		return nil, err
	}
	// Three more chunks ahead keep the source busy while this one travels.
	for ahead := range int64(4) {
		next := job
		next.Chunk += ahead
		length, err := chunkLength(offer, next.Entry, next.Chunk)
		if err != nil || s.jobs[next] != nil || s.hasChunk(next) {
			continue
		}
		// Chunks on their way count as full ones, so that they cannot take the last space from this one.
		if s.stored+int64(len(s.jobs))*chunkSize+length > s.quota {
			if ahead == 0 {
				return nil, &APIError{507, "the relay's cache is full"}
			}
			break
		}
		s.jobs[next] = &jobState{device: offer.Device}
		s.wake()
	}
	failed := func() bool { return s.jobs[job] != nil && s.jobs[job].failed }
	s.waitFor(r.Context(), func() bool { return failed() || s.hasChunk(job) })
	data, err := os.ReadFile(s.chunkPath(job))
	if err == nil {
		return data, nil
	}
	if failed() {
		return nil, &APIError{410, "the file changed or is gone; copy it again"}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return nil, err
}

func (s *Relay) putChunk(r *http.Request, board string) (any, error) {
	data, err := readBody(r, chunkSize)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	job, _, length, err := s.transfer(r, board)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != length || r.Header.Get(hashHeader) != digest(data) {
		return nil, &APIError{400, "the chunk was damaged on its way"}
	}
	if s.hasChunk(job) {
		return map[string]bool{"stored": true}, nil // The first upload stays: readers have it.
	}
	if s.stored+length > s.quota {
		return nil, &APIError{507, "the relay's cache is full"}
	}
	if err = saveBytes(s.chunkPath(job), data); err != nil {
		return nil, err
	}
	s.stored += length
	delete(s.jobs, job)
	s.wake()
	return map[string]bool{"stored": true}, nil
}

// failChunk is the source's answer when it cannot read a file any more.
func (s *Relay) failChunk(r *http.Request, board string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	job, _, _, err := s.transfer(r, board)
	if err != nil {
		return nil, err
	}
	if state := s.jobs[job]; state != nil {
		state.failed = true
		s.wake()
	}
	return map[string]bool{"stored": false}, nil
}

func (s *Relay) getJobs(r *http.Request, board string) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := []Job{}
	s.waitFor(r.Context(), func() bool {
		for job, state := range s.jobs {
			if job.Board == board && state.device == r.URL.Query().Get("device") && !state.failed {
				jobs = append(jobs, job)
			}
		}
		return len(jobs) > 0
	})
	slices.SortFunc(jobs, func(a, b Job) int { return cmp.Compare(a.Chunk, b.Chunk) })
	return jobs, nil
}

// clean deletes expired transfers and counts the bytes of the others.
func (s *Relay) clean() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	leases, err := filepath.Glob(s.transferDir("*", "*") + "/offer.json")
	if err != nil {
		return err
	}
	s.stored = 0
	for _, lease := range leases {
		dir := filepath.Dir(lease)
		var offer Offer
		if loadJSON(lease, &offer) != nil || offer.expired() {
			if err = os.RemoveAll(dir); err != nil {
				return err
			}
			continue
		}
		chunks, err := filepath.Glob(filepath.Join(dir, "*-*"))
		if err != nil {
			return err
		}
		for _, chunk := range chunks {
			if info, err := os.Stat(chunk); err == nil {
				s.stored += info.Size()
			}
		}
	}
	for job := range s.jobs {
		if _, err := os.Stat(s.transferDir(job.Board, job.Offer)); err != nil {
			delete(s.jobs, job)
		}
	}
	return nil
}

func (s *Relay) cleanForever() {
	for range time.Tick(cleanInterval) {
		if err := s.clean(); err != nil {
			fmt.Fprintln(os.Stderr, "copier: could not delete expired copies:", err)
		}
	}
}
