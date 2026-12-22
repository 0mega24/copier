package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Config struct {
	URL       string `json:"url"`
	Token     string `json:"token"`
	Board     string `json:"board"`
	AllowHTTP bool   `json:"allow_http,omitempty"`
}

// Client talks to one board of a relay. Without a URL it can still read this machine's own copies.
type Client struct {
	Config
	http http.Client
}

func configPath() string { return filepath.Join(configDir(), "config.json") }

func readConfig() (Config, error) {
	c := Config{Board: "default"}
	if err := loadJSON(configPath(), &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return c, fmt.Errorf("%s: %w", configPath(), err)
	}
	for name, value := range map[string]*string{"COPIER_URL": &c.URL, "COPIER_TOKEN": &c.Token, "COPIER_BOARD": &c.Board} {
		if v, ok := os.LookupEnv(name); ok {
			*value = v
		}
	}
	return c, nil
}

// readToken returns the first token, so the relay's own token file also works for a client.
func readToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(string(b)) {
		if fields := strings.Fields(line); len(fields) > 0 && !strings.HasPrefix(fields[0], "#") {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("no token in %s", path)
}

func isLoopback(host string) bool { return host == "localhost" || net.ParseIP(host).IsLoopback() }

func newClient(c Config) (*Client, error) {
	u, err := url.Parse(c.URL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("no valid relay URL; use copier join or COPIER_URL")
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) && !c.AllowHTTP {
		return nil, fmt.Errorf("plain HTTP sends the clipboard and the token in the clear; use HTTPS or an SSH tunnel, or --allow-http on a trusted VPN")
	}
	if len(c.Token) < minToken {
		return nil, fmt.Errorf("a token has at least %d characters; use copier join --token-file or COPIER_TOKEN", minToken)
	}
	if !namePattern.MatchString(c.Board) {
		return nil, fmt.Errorf("a board name has 1 to 64 letters, digits, _ or -")
	}
	c.URL = strings.TrimRight(c.URL, "/")
	// A redirect could send the token to another host.
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{Config: c, http: http.Client{CheckRedirect: noRedirect}}, nil
}

// namespace keeps cached copies of different relays and boards apart.
func (c *Client) namespace() string { return digest([]byte(c.URL + "\n" + c.Board))[:20] }

// call sends one request and tries again when the network or the relay fails. Every request is safe
// to repeat: the relay knows a copy by its ID and a chunk by its place.
func (c *Client) call(ctx context.Context, timeout time.Duration, method, suffix string, body []byte) (data []byte, err error) {
	if c.URL == "" {
		return nil, fmt.Errorf("no relay is configured; use copier join")
	}
	for attempt := range 3 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
			}
		}
		data, err = c.callOnce(ctx, timeout, method, suffix, body)
		var api *APIError
		if err == nil || (errors.As(err, &api) && api.Status < 500 && api.Status != 429) {
			break
		}
	}
	return data, err
}

func (c *Client) callOnce(ctx context.Context, timeout time.Duration, method, suffix string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.URL+"/v1/boards/"+c.Board+suffix, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set(hashHeader, digest(body))
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if hash := resp.Header.Get(hashHeader); hash != "" && hash != digest(data) {
		return nil, fmt.Errorf("the relay's answer was damaged on its way")
	}
	if resp.StatusCode == http.StatusAccepted {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		api := &APIError{Status: resp.StatusCode}
		if json.Unmarshal(data, api) != nil || api.Message == "" {
			api.Message = "is this a copier relay?"
		}
		return nil, api
	}
	return data, nil
}

func (c *Client) json(ctx context.Context, method, suffix string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	data, err := c.call(ctx, 2*longPoll, method, suffix, body)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func (c *Client) latest(ctx context.Context) (clip Clip, err error) {
	if err = c.json(ctx, "GET", "", nil, &clip); err != nil {
		return clip, err
	}
	return clip, clip.check()
}

// next waits for a copy that is newer than the given one.
func (c *Client) next(ctx context.Context, after Clip) (clip Clip, err error) {
	for {
		suffix := fmt.Sprintf("?after=%d&epoch=%s", after.Revision, after.Epoch)
		if err = c.json(ctx, "GET", suffix, nil, &clip); err != nil {
			return clip, err
		}
		if clip.Revision > after.Revision || (after.Epoch != "" && clip.Epoch != after.Epoch) {
			return clip, clip.check()
		}
	}
}

func (c *Client) history(ctx context.Context) (clips []Clip, err error) {
	if err = c.json(ctx, "GET", "/history", nil, &clips); err != nil {
		return nil, err
	}
	for _, clip := range clips {
		if err = clip.check(); err != nil {
			return nil, err
		}
	}
	return clips, nil
}

func origin() string {
	if v := os.Getenv("COPIER_DEVICE"); v != "" {
		return v
	}
	host, _ := os.Hostname()
	return host
}

// publish makes the offer the newest copy of the board. Small copies go to the relay now, so a
// reader does not need this machine. The background agent sends the others when somebody reads them.
func (c *Client) publish(ctx context.Context, offer Offer, note string) (clip Clip, err error) {
	if err = checkNote(note); err != nil {
		return clip, err
	}
	clip = Clip{ID: newID(), Origin: origin(), Note: note, Offer: offer}
	if err = c.json(ctx, "PUT", "", clip, &clip); err != nil {
		return clip, err
	}
	device, err := deviceID()
	if err != nil || device != offer.Device {
		return clip, err
	}
	if offer.size() <= maxClip && len(offer.Entries) <= maxEager {
		if err = c.upload(ctx, offer); err == nil {
			return clip, nil
		}
		fmt.Fprintln(os.Stderr, "copier: the relay does not have the bytes yet:", err)
	}
	fmt.Fprintln(os.Stderr, "copier: keep this machine on until the copy is pasted")
	return clip, c.background("agent", c.Config)
}
