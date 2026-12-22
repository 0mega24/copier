package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTokenOpensOnlyItsBoards(t *testing.T) {
	const agent = "agent-token-0123456789"
	relay, _ := startRelay(t, "# desktops\n"+testToken+"\n\n"+agent+" agents,ci\n")
	chunk := "/chunks/" + newID() + "/0/0"
	for _, test := range []struct {
		token, path string
		want        int
	}{
		{testToken, "default", 200},
		{testToken, "agents", 200},
		{testToken, "agents" + chunk, 404},
		{agent, "agents", 200},
		{agent, "ci/history", 200},
		{agent, "default", 403},
		{agent, "default/history", 403},
		{agent, "default/jobs", 403},
		{agent, "default" + chunk, 403},
		{agent + " agents,ci", "agents", 401},
		{"", "agents", 401},
	} {
		answer := httptest.NewRecorder()
		request := httptest.NewRequest("GET", "/v1/boards/"+test.path, nil)
		request.Header.Set("Authorization", "Bearer "+test.token)
		relay.ServeHTTP(answer, request)
		if answer.Code != test.want {
			t.Errorf("GET %s with %q = %d, want %d", test.path, test.token, answer.Code, test.want)
		}
	}
	for _, bad := range []string{"", "# only a comment", "short", testToken + " bad/board", testToken + " a b", testToken + " a,"} {
		if _, err := parseGrants(bad); err == nil {
			t.Errorf("parseGrants(%q) accepted a bad file", bad)
		}
	}
}

func TestLostAnswerDoesNotCopyTwice(t *testing.T) {
	relay, c := fixture(t)
	var dropped atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" && dropped.CompareAndSwap(false, true) {
			relay.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		relay.ServeHTTP(w, r)
	}))
	defer server.Close()
	c.URL = server.URL
	if clip := c.mustPublish(t, textOffer(t, "once")); clip.Revision != 1 || !dropped.Load() {
		t.Fatalf("revision = %d, dropped = %v", clip.Revision, dropped.Load())
	}
	if clips, err := c.history(t.Context()); err != nil || len(clips) != 1 {
		t.Fatalf("history = %v, %v; want one copy", clips, err)
	}
}

func TestRelayKeepsCopiesOnDisk(t *testing.T) {
	relay, c := fixture(t)
	want := c.mustPublish(t, textOffer(t, "kept"))
	path := relay.path
	relay.path = t.TempDir() // A directory: nothing can be saved now.
	if _, err := c.publish(t.Context(), textOffer(t, "not saved"), ""); err == nil {
		t.Fatal("the relay accepted a copy that it could not save")
	}
	again, err := newRelay(path, testToken, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.latest("default"); got.ID != want.ID || got.Epoch != want.Epoch || again.stored != int64(len("kept")) {
		t.Fatalf("after a restart: %+v with %d bytes", got, again.stored)
	}
}

func TestRelayForgetsOldCopies(t *testing.T) {
	relay, c := fixture(t)
	offer := textOffer(t, "again and again")
	for range historyLimit + 5 {
		c.mustPublish(t, offer)
	}
	clips, err := c.history(t.Context())
	if err != nil || len(clips) != historyLimit || clips[0].Revision != 6 {
		t.Fatalf("history has %d copies, %v", len(clips), err)
	}
	offer.Expires = time.Now().Add(-time.Minute).Unix()
	if err = saveJSON(filepath.Join(relay.transferDir("default", offer.ID), "offer.json"), offer); err != nil {
		t.Fatal(err)
	}
	newMachine(t)
	var api *APIError
	if _, err = c.readChunk(t.Context(), offer, 0, 0); !errors.As(err, &api) || api.Status != 410 {
		t.Fatalf("an expired copy gave %v, want 410", err)
	}
	if err = relay.clean(); err != nil || relay.stored != 0 {
		t.Fatalf("clean() = %v, %d bytes left", err, relay.stored)
	}
}

func TestNextWaitsForANewerCopy(t *testing.T) {
	_, c := fixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), longPoll-time.Second)
	defer cancel()
	c.mustPublish(t, textOffer(t, "first"))
	got := make(chan uint64, 1)
	go func() {
		clip, err := c.next(ctx, Clip{Revision: 1})
		if err != nil {
			t.Error(err)
		}
		got <- clip.Revision
	}()
	c.mustPublish(t, textOffer(t, "second"))
	if revision := <-got; revision != 2 {
		t.Fatalf("next() = revision %d, want 2", revision)
	}
}

func TestOfferCheck(t *testing.T) {
	good := Offer{ID: newID(), Device: newID(), Kind: kindFiles, Expires: 1, Entries: []Entry{
		{Name: "folder", Dir: true}, {Name: "folder/file", Size: 3},
	}}
	if err := good.check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Offer){
		"path out of the folder": func(o *Offer) { o.Entries[0].Name = "../escape" },
		"absolute path":          func(o *Offer) { o.Entries[0].Name = "/etc" },
		"hidden parent":          func(o *Offer) { o.Entries[1].Name = "other/file" },
		"file as a folder":       func(o *Offer) { o.Entries[0].Dir = false },
		"same name twice":        func(o *Offer) { o.Entries[1].Name = "folder" },
		"negative size":          func(o *Offer) { o.Entries[1].Size = -1 },
		"too large":              func(o *Offer) { o.Entries[1].Size = maxOfferBytes + 1 },
		"line break":             func(o *Offer) { o.Entries[1].Name = "folder/a\nb" },
		"bad ID":                 func(o *Offer) { o.ID = "../../x" },
		"unknown kind":           func(o *Offer) { o.Kind = "other" },
		"nothing":                func(o *Offer) { o.Entries = nil },
		"clipboard over 32 MiB": func(o *Offer) {
			o.Kind, o.Entries = kindFormats, []Entry{{Name: "a", Size: maxClip}, {Name: "b", Size: 1}}
		},
	} {
		bad := good
		bad.Entries = append([]Entry{}, good.Entries...)
		if change(&bad); bad.check() == nil {
			t.Errorf("accepted: %s", name)
		}
	}
}

func TestPlainHTTPNeedsPermission(t *testing.T) {
	for url, want := range map[string]bool{
		"http://127.0.0.1:1": true, "http://localhost:1": true, "https://clip.example.com": true,
		"http://192.0.2.1": false, "ftp://localhost": false, "https://user@host": false, "": false,
	} {
		if _, err := newClient(Config{URL: url, Token: testToken, Board: "default"}); (err == nil) != want {
			t.Errorf("newClient(%q) = %v, want accepted = %v", url, err, want)
		}
	}
	if _, err := newClient(Config{URL: "http://192.0.2.1", Token: testToken, Board: "default", AllowHTTP: true}); err != nil {
		t.Error(err)
	}
}

// A relay can be wrong or hostile. Its names become paths on this machine.
func TestClientChecksOffersFromTheRelay(t *testing.T) {
	offer := Offer{ID: newID(), Device: newID(), Kind: kindFiles, Expires: 1, Entries: []Entry{{Name: "../escaped"}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clip := Clip{Revision: 1, Offer: offer}
		if strings.HasSuffix(r.URL.Path, "/history") {
			_ = json.NewEncoder(w).Encode([]Clip{clip})
			return
		}
		_ = json.NewEncoder(w).Encode(clip)
	}))
	defer server.Close()
	c, err := newClient(Config{URL: server.URL, Token: testToken, Board: "default"})
	if err != nil {
		t.Fatal(err)
	}
	_, latest := c.latest(t.Context())
	_, next := c.next(t.Context(), Clip{})
	_, history := c.history(t.Context())
	if latest == nil || next == nil || history == nil {
		t.Fatalf("accepted a bad name: latest %v, next %v, history %v", latest, next, history)
	}
}

func TestRelayRefusesACopyThatStaysTooLong(t *testing.T) {
	_, c := fixture(t)
	offer := textOffer(t, "forever")
	offer.Expires = time.Now().Add(3 * offerLifetime).Unix()
	if _, err := c.publish(t.Context(), offer, ""); err == nil {
		t.Fatal("the relay keeps this copy for three days")
	}
}
