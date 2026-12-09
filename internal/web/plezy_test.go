package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestPlezyLink(t *testing.T) {
	ref := core.PlexRef{Server: "abc123", Key: "4567"}
	if got := plezyLink(true, "abc123", ref); got != "plezy://play?server=abc123&id=4567" {
		t.Fatalf("link: %q", got)
	}
	// Odd characters are escaped, so the link can't grow extra parameters.
	if got := plezyLink(true, "a b&c", core.PlexRef{Server: "a b&c", Key: "1&x=2"}); got != "plezy://play?server=a+b%26c&id=1%26x%3D2" {
		t.Fatalf("escaping: %q", got)
	}
	for name, c := range map[string]struct {
		on      bool
		machine string
		ref     core.PlexRef
	}{
		"setting off":      {false, "abc123", ref},
		"no rating key":    {true, "abc123", core.PlexRef{Server: "abc123"}},
		"server not known": {true, "", ref},
		"another server":   {true, "new-server", ref},
		"item not in Plex": {true, "abc123", core.PlexRef{}},
	} {
		if got := plezyLink(c.on, c.machine, c.ref); got != "" {
			t.Errorf("%s: want no link, got %q", name, got)
		}
	}
}

// plezyServer is a test site whose Plex server answers /identity.
func plezyServer(t *testing.T, on bool, machine string) (http.Handler, *store.Store) {
	t.Helper()
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/identity" && machine != "" {
			json.NewEncoder(w).Encode(map[string]any{"MediaContainer": map[string]any{"machineIdentifier": machine}})
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(px.Close)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: 24 * time.Hour, WatchedPercent: 80, PlezyButtons: on}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, plex.NewClient(px.URL, "tok"), nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	return New(cfg, st, eng, log).Handler(), st
}

func seedPlezy(t *testing.T, st *store.Store, server string) (movie, ep, loose model.Media) {
	t.Helper()
	ctx := context.Background()
	movie = model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	ep = model.Media{Kind: model.Episode, ShowTitle: "Dark", Season: 1, Episode: 2, Title: "Lies"}
	loose = model.Media{Kind: model.Movie, Title: "Not In Plex", Year: 2001}
	for _, m := range []*model.Media{&movie, &ep, &loose} {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	for _, it := range []*store.PlexItem{
		{ServerID: server, RatingKey: "101", Type: "movie", Title: "Heat", Year: 1995, Data: []byte(`{}`)},
		{ServerID: server, RatingKey: "200", Type: "show", Title: "Dark", Data: []byte(`{}`)},
		{ServerID: server, RatingKey: "202", Type: "episode", Title: "Lies", GrandparentTitle: "Dark", ParentKey: "201",
			ParentIndex: 1, Index: 2, Data: []byte(`{}`)},
	} {
		if _, err := st.SaveItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	return
}

func TestPlayInPlezyButtons(t *testing.T) {
	h, st := plezyServer(t, true, "srv1")
	movie, ep, loose := seedPlezy(t, st, "srv1")
	st.RecordPlay(context.Background(), ep.ID, "sam", time.Unix(1700000000, 0), "plex-webhook", "TV", false)
	c := newClient(t, h, "10.0.0.7")

	for page, want := range map[string]string{
		fmt.Sprintf("/title/%d", movie.ID): `href="plezy://play?server=srv1&amp;id=101"`,
		fmt.Sprintf("/title/%d", ep.ID):    `href="plezy://play?server=srv1&amp;id=202"`,
		"/show?t=Dark":                     `href="plezy://play?server=srv1&amp;id=200"`,
		"/show?t=Dark&s=1":                 `href="plezy://play?server=srv1&amp;id=201"`,
	} {
		body := c.get(page).Body.String()
		if !strings.Contains(body, want) || !strings.Contains(body, "▶ Play in Plezy") {
			t.Errorf("%s: no Play in Plezy button %s", page, want)
		}
	}
	if body := c.get(fmt.Sprintf("/title/%d", loose.ID)).Body.String(); strings.Contains(body, "Play in Plezy") {
		t.Error("a title that isn't in Plex has no Plezy button")
	}

	// The apps read it from the page's JSON.
	w := c.do("GET", fmt.Sprintf("/title/%d", movie.ID), nil, map[string]string{"Accept": "application/json"})
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("page JSON: %v %s", err, w.Body.String())
	}
	if got["Plezy"] != "plezy://play?server=srv1&id=101" {
		t.Fatalf("page JSON Plezy: %v", got["Plezy"])
	}
}

func TestPlayInPlezyHidden(t *testing.T) {
	for name, c := range map[string]struct {
		on      bool
		machine string
	}{
		"setting off":           {false, "srv1"},
		"server id unknown":     {true, ""},
		"archive of old server": {true, "srv2"},
	} {
		h, st := plezyServer(t, c.on, c.machine)
		movie, _, _ := seedPlezy(t, st, "srv1")
		cl := newClient(t, h, "10.0.0.8")
		if body := cl.get(fmt.Sprintf("/title/%d", movie.ID)).Body.String(); strings.Contains(body, "plezy:") || strings.Contains(body, "Play in Plezy") {
			t.Errorf("%s: Plezy button shown", name)
		}
		w := cl.do("GET", fmt.Sprintf("/title/%d", movie.ID), nil, map[string]string{"Accept": "application/json"})
		if strings.Contains(w.Body.String(), "Plezy") {
			t.Errorf("%s: page JSON has a Plezy link", name)
		}
	}
}
