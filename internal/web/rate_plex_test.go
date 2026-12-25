package web

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A rating goes to Plex only from the person whose account it is.
func TestOwnPlexOnly(t *testing.T) {
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/identity":
			io.WriteString(w, `{"MediaContainer":{"machineIdentifier":"m"}}`)
		case "/accounts":
			io.WriteString(w, `{"MediaContainer":{"Account":[{"id":1,"name":"alice"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer px.Close()
	told := make(chan string, 4)
	fr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		told <- r.Method + " " + r.URL.Path + " " + in["key"] + " " + in["what"] + " " + r.Header.Get("Authorization")
	}))
	defer fr.Close()
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{AdminUser: "admin", FrontarrURL: fr.URL, FrontarrKey: "k"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, st, core.New(context.Background(), cfg, st, plex.NewClient(px.URL, "tok"), nil, log), log)

	as := func(p permSet) context.Context { return context.WithValue(context.Background(), permKey{}, p) }
	for _, c := range []struct {
		name string
		p    permSet
		user string
		want bool
	}{
		{"the owner, own account", permSet{owner: true, admin: true}, "Alice", true},
		{"the owner, for someone else", permSet{owner: true, admin: true}, "bob", false},
		{"another admin, for the owner", permSet{admin: true}, "alice", false},
		{"a person, own account", permSet{user: "b", plexUser: "bob"}, "bob", true},
		{"a person, for the owner", permSet{user: "b", plexUser: "bob"}, "alice", false},
		{"nobody", permSet{}, "", false},
	} {
		if got := s.ownPlex(as(c.p), c.user); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}

	// The paired address is kept for the whole process; another test may have left one.
	pairing.Lock()
	home, away, key := pairing.url, pairing.away, pairing.key
	pairing.url, pairing.away, pairing.key = fr.URL, "", "k"
	pairing.Unlock()
	defer func() {
		pairing.Lock()
		pairing.url, pairing.away, pairing.key = home, away, key
		pairing.Unlock()
	}()
	s.tellFrontarrRated("bob", false, "9") // other people's come with its next look
	s.tellFrontarrRated("alice", true, "10")
	select {
	case got := <-told:
		if got != "POST /api/changed 10 rating Bearer k" {
			t.Errorf("told %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Error("Frontarr wasn't told")
	}

	for in, want := range map[string]string{core.PlexTook: "in Plex now", core.PlexLater: "as soon as it does", core.PlexMissing: "isn't in Plex", "": "Rated 8 of 10."} {
		if got := ratingMessage(8, nil, in); !strings.Contains(got, want) {
			t.Errorf("%q: %s", in, got)
		}
	}
}

// Pressing a star: the page's own form, all the way to Plex.
func TestAStarReachesPlex(t *testing.T) {
	const heat = `{"ratingKey":"10","type":"movie","title":"Heat","year":1995,"guid":"plex://movie/heat","librarySectionID":1,"updatedAt":5,"addedAt":5,"Guid":[{"id":"imdb://tt0113277"}]}`
	wrote := make(chan string, 4)
	px := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case r.Method != http.MethodGet:
			wrote <- r.Method + " " + p + " " + r.URL.Query().Get("key") + " " + r.URL.Query().Get("rating")
		case p == "/identity":
			io.WriteString(w, `{"MediaContainer":{"machineIdentifier":"m"}}`)
		case p == "/accounts":
			io.WriteString(w, `{"MediaContainer":{"Account":[{"id":1,"name":"alice"}]}}`)
		case p == "/library/sections":
			io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"1","type":"movie","title":"Movies"}]}}`)
		case p == "/library/sections/1/all", p == "/library/metadata/10":
			io.WriteString(w, `{"MediaContainer":{"size":1,"totalSize":1,"Metadata":[`+heat+`]}}`)
		default:
			io.WriteString(w, `{"MediaContainer":{}}`)
		}
	}))
	defer px.Close()
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", WatchedPercent: 80}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(ctx, cfg, st, plex.NewClient(px.URL, "tok"), nil, log)
	c := newClient(t, New(cfg, st, eng, log).Handler(), "10.0.0.1")
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	st.UpsertMedia(ctx, &m)

	// The film isn't in the copy of Plex yet: Plex is asked for it.
	code, out := formJSON(c, fmt.Sprintf("/title/%d/rate", m.ID), url.Values{"rating": {"8"}, "user": {"alice"}})
	if code != 200 || out["plex"] != "now" || !strings.Contains(fmt.Sprint(out["message"]), "in Plex now") {
		t.Fatalf("%d %v", code, out)
	}
	if got := <-wrote; got != "PUT /:/rate 10 8" {
		t.Errorf("Plex got %q", got)
	}
	// For someone else it stays here.
	if _, out := formJSON(c, fmt.Sprintf("/title/%d/rate", m.ID), url.Values{"rating": {"3"}, "user": {"bob"}}); out["plex"] != "" || len(wrote) != 0 {
		t.Errorf("someone else's: %v", out)
	}
}
