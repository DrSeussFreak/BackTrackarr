package core

// "Watching now" in Discord: one message for each person Frontarr says is
// watching, changed in place as they pause or pick something else, and
// deleted when they stop. It is posted silently, so nobody's phone buzzes.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// WatchStatus is what one person is doing in Frontarr.
type WatchStatus struct {
	Channel  string `json:"channel"`
	Who      string `json:"who"` // tells people apart; never shown
	Person   string `json:"person"`
	State    string `json:"state"` // playing, paused or stopped
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	Device   string `json:"device"`
	Position int64  `json:"position"` // ms
	Duration int64  `json:"duration"`
}

// ErrNoChannel is a channel that isn't in the list any more.
var ErrNoChannel = errors.New("no such channel")

// errGone is a message or webhook Discord no longer has.
var errGone = errors.New("Discord no longer has that message")

const (
	statusKV    = "frontarr_status"
	statusStale = 12 * time.Minute // Frontarr renews one every few minutes
)

type statusUp struct {
	Channel string `json:"channel"`
	Message string `json:"message"`
	Text    string `json:"text"`
	Seen    int64  `json:"seen"`
}

func (e *Engine) statuses(ctx context.Context) map[string]statusUp {
	m := map[string]statusUp{}
	if v, err := e.st.GetKV(ctx, statusKV); err == nil && v != "" {
		_ = json.Unmarshal([]byte(v), &m)
	}
	return m
}

func (e *Engine) keepStatuses(ctx context.Context, m map[string]statusUp) error {
	b, _ := json.Marshal(m)
	return e.st.SetKV(ctx, statusKV, string(b))
}

func (e *Engine) channelHook(ctx context.Context, id string) string {
	for _, c := range e.NotifySettings(ctx).Channels {
		if c.ID == id {
			return c.URL
		}
	}
	return ""
}

var plainDiscord = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "`", "\\`", "|", `\|`, "<", `\<`, "[", `\[`, "\n", " ")

func statusText(s WatchStatus, now time.Time) string {
	verb := "is watching"
	if s.Kind == "track" {
		verb = "is listening to"
	}
	if s.State == "paused" {
		verb = "paused"
	}
	t := fmt.Sprintf("**%s** %s **%s**", plainDiscord.Replace(cut(s.Person, 80)), verb, plainDiscord.Replace(cut(s.Title, 250)))
	if s.Device != "" {
		t += " on " + plainDiscord.Replace(cut(s.Device, 60))
	}
	if s.State == "playing" && s.Kind != "track" && s.Duration > s.Position && s.Position >= 0 {
		end := now.Add(time.Duration(s.Duration-s.Position) * time.Millisecond).Round(time.Minute)
		t += fmt.Sprintf(" · ends <t:%d:t>", end.Unix()) // shown in each reader's own time zone
	}
	return t
}

// SetWatchStatus puts up, changes or takes down one person's status.
func (e *Engine) SetWatchStatus(ctx context.Context, s WatchStatus) error {
	e.statusMu.Lock()
	defer e.statusMu.Unlock()
	up := e.statuses(ctx)
	was, had := up[s.Who]
	if s.State == "stopped" {
		if !had {
			return nil
		}
		if err := e.dropStatus(ctx, was); err != nil {
			// Left for the sweep, which tries again.
			was.Seen = 0
			up[s.Who] = was
			_ = e.keepStatuses(ctx, up)
			return err
		}
		delete(up, s.Who)
		return e.keepStatuses(ctx, up)
	}
	hook := e.channelHook(ctx, s.Channel)
	if hook == "" {
		return ErrNoChannel
	}
	now := time.Now()
	text := statusText(s, now)
	if had && was.Channel != s.Channel {
		_ = e.dropStatus(ctx, was)
		had = false
	}
	id := was.Message
	if had && was.Text != text {
		if _, err := e.hookMessage(ctx, http.MethodPatch, hook, was.Message, text); errors.Is(err, errGone) {
			had = false // someone deleted it: put up a new one
		} else if err != nil {
			return err
		}
	}
	if !had {
		var err error
		if id, err = e.hookMessage(ctx, http.MethodPost, hook, "", text); err != nil {
			return err
		}
	}
	up[s.Who] = statusUp{Channel: s.Channel, Message: id, Text: text, Seen: now.Unix()}
	return e.keepStatuses(ctx, up)
}

func (e *Engine) dropStatus(ctx context.Context, was statusUp) error {
	hook := e.channelHook(ctx, was.Channel)
	if hook == "" {
		return nil // the channel left the list, and its address with it
	}
	if _, err := e.hookMessage(ctx, http.MethodDelete, hook, was.Message, ""); err != nil && !errors.Is(err, errGone) {
		return err
	}
	return nil
}

// SweepWatchStatus takes down what Frontarr stopped renewing, for example
// because it was switched off in the middle of a film.
func (e *Engine) SweepWatchStatus(ctx context.Context, now time.Time) {
	e.statusMu.Lock()
	defer e.statusMu.Unlock()
	up := e.statuses(ctx)
	changed := false
	for who, s := range up {
		if now.Unix()-s.Seen < int64(statusStale/time.Second) {
			continue
		}
		if e.dropStatus(ctx, s) == nil {
			delete(up, who)
			changed = true
		}
	}
	if changed {
		_ = e.keepStatuses(ctx, up)
	}
}

// RunWatchStatus sweeps every two minutes.
func (e *Engine) RunWatchStatus(ctx context.Context) {
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			e.SweepWatchStatus(ctx, now)
		}
	}
}

// hookMessage posts (answering with the message's id), changes or deletes a
// webhook's own message. Errors never name the address: it holds the secret.
func (e *Engine) hookMessage(ctx context.Context, method, hook, id, text string) (string, error) {
	if !webhookAllowed(hook) {
		return "", errors.New("not a Discord webhook address")
	}
	u, err := url.Parse(hook)
	if err != nil {
		return "", errors.New("not a Discord webhook address")
	}
	u.RawQuery = ""
	var body []byte
	switch method {
	case http.MethodPost:
		u.RawQuery = "wait=true"
		body, _ = json.Marshal(map[string]any{"username": "Frontarr", "content": text, "flags": 4096, "allowed_mentions": map[string]any{"parse": []string{}}})
	default:
		u.Path = strings.TrimRight(u.Path, "/") + "/messages/" + url.PathEscape(id)
		if method == http.MethodPatch {
			body, _ = json.Marshal(map[string]any{"content": text, "allowed_mentions": map[string]any{"parse": []string{}}})
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
		if err != nil {
			return "", errors.New("not a Discord webhook address")
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := e.notes.httpClient().Do(req)
		if err != nil {
			return "", errors.New("couldn't reach Discord")
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		switch {
		case resp.StatusCode < 300:
			var out struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(msg, &out)
			if method == http.MethodPost && out.ID == "" {
				return "", errors.New("Discord didn't say which message it made")
			}
			return out.ID, nil
		case resp.StatusCode == http.StatusNotFound:
			return "", errGone
		case resp.StatusCode == http.StatusTooManyRequests && attempt == 0:
			var rl struct {
				RetryAfter float64 `json:"retry_after"`
			}
			_ = json.Unmarshal(msg, &rl)
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(min(time.Duration(rl.RetryAfter*float64(time.Second))+250*time.Millisecond, 8*time.Second)):
			}
		default:
			return "", fmt.Errorf("Discord refused it (%d)", resp.StatusCode)
		}
	}
	return "", errors.New("Discord kept asking to wait")
}
