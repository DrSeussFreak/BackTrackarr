package plex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Plex tells its own apps what happens over a websocket it keeps open.
// Listening changes nothing on the server.
const liveRoute = "/:/websockets/notifications"

var (
	livePing = 30 * time.Second
	// Its own client: a websocket needs the bare connection, which the shared
	// transport's wrapping would hide. It never follows a redirect, so the
	// token can't go anywhere but to the server it belongs to.
	liveDial = &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 10 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
)

// Change is what one message from Plex says changed.
type Change struct {
	Items    []string // titles Plex finished working on, or removed
	Sections []string // libraries whose scan ended
	Scan     bool     // a scan ended, and Plex didn't say where
}

type flexInt int

func (n *flexInt) UnmarshalJSON(b []byte) error {
	i, err := strconv.Atoi(strings.Trim(string(b), `"`))
	if err == nil {
		*n = flexInt(i)
	}
	return nil // anything else is 0, and is skipped
}

func parseChange(b []byte) (c Change) {
	var n struct {
		C struct {
			Timeline []struct {
				Identifier string  `json:"identifier"`
				Item       flexInt `json:"itemID"`
				Type       flexInt `json:"type"`
				State      flexInt `json:"state"`
			} `json:"TimelineEntry"`
			Activity []struct {
				Event    string `json:"event"`
				Activity struct {
					Type    string `json:"type"`
					Context struct {
						Section flexInt `json:"librarySectionID"`
					} `json:"Context"`
				} `json:"Activity"`
			} `json:"ActivityNotification"`
			Status []struct {
				Title string `json:"title"`
				Name  string `json:"notificationName"`
			} `json:"StatusNotification"`
		} `json:"NotificationContainer"`
	}
	if json.Unmarshal(b, &n) != nil {
		return c
	}
	for _, t := range n.C.Timeline {
		// 5: done with the title. 9: removed. Playlists (15) and collections
		// (18) come with the regular refresh.
		if t.Identifier != "" && t.Identifier != "com.plexapp.plugins.library" || t.State != 5 && t.State != 9 || t.Item <= 0 || t.Type == 15 || t.Type == 18 {
			continue
		}
		c.Items = append(c.Items, strconv.Itoa(int(t.Item)))
	}
	for _, a := range n.C.Activity {
		if a.Event == "ended" && a.Activity.Type == "library.update.section" {
			if s := int(a.Activity.Context.Section); s > 0 {
				c.Sections = append(c.Sections, strconv.Itoa(s))
			} else {
				c.Scan = true
			}
		}
	}
	for _, s := range n.C.Status {
		if s.Name == "LIBRARY_UPDATE" && strings.Contains(strings.ToLower(s.Title), "complete") {
			c.Scan = true
		}
	}
	return c
}

// Listen hears Plex's changes until the connection ends. The token travels in
// a header, and is taken out of any error.
func (c *Client) Listen(ctx context.Context, connected func(), heard func(Change)) error {
	clean := func(err error) error {
		s := err.Error()
		if c.Token != "" {
			s = strings.ReplaceAll(s, c.Token, "…")
		}
		return errors.New(s)
	}
	h := http.Header{"X-Plex-Token": {c.Token}, "X-Plex-Client-Identifier": {"backtrackarr"}, "X-Plex-Product": {"BackTrackarr"}}
	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	ws, resp, err := websocket.Dial(dctx, c.BaseURL+liveRoute, &websocket.DialOptions{HTTPClient: liveDial, HTTPHeader: h})
	cancel()
	if err != nil {
		switch {
		case resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403):
			return ErrUnauthorized
		case resp != nil && resp.StatusCode != http.StatusSwitchingProtocols:
			return fmt.Errorf("Plex, or something in front of it, doesn't offer live changes here (HTTP %d)", resp.StatusCode)
		}
		return clean(err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(4 << 20)
	connected()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() { // a connection can die without a word
		t := time.NewTicker(livePing)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err := ws.Ping(pctx)
			cancel()
			if err != nil {
				stop(errors.New("Plex stopped answering"))
				return
			}
		}
	}()
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			if why := context.Cause(ctx); why != nil {
				return why
			}
			return fmt.Errorf("the connection ended: %w", clean(err))
		}
		heard(parseChange(b))
	}
}

// Count is how many items of one type a library holds.
func (c *Client) Count(ctx context.Context, section string, typ int) (int, error) {
	var rc rawContainer
	err := c.getJSON(ctx, "/library/sections/"+section+"/all", map[string][]string{"type": {strconv.Itoa(typ)},
		"X-Plex-Container-Start": {"0"}, "X-Plex-Container-Size": {"0"}}, &rc)
	return rc.MediaContainer.TotalSize, err
}

// Titled finds the items of one type in a library whose title contains the
// given words.
func (c *Client) Titled(ctx context.Context, section string, typ int, title string) ([]json.RawMessage, error) {
	items, _, err := c.Page(ctx, "/library/sections/"+section+"/all", map[string][]string{"type": {strconv.Itoa(typ)}, "title": {title}, "includeGuids": {"1"}}, 0, 50)
	return items, err
}
