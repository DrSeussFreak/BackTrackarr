package core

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
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// kindSink is a ready service of a given kind that only records.
type kindSink struct{ name, kind string }

func (k kindSink) Name() string                                     { return k.name }
func (k kindSink) Label() string                                    { return strings.ToUpper(k.name[:1]) + k.name[1:] }
func (k kindSink) Kind() string                                     { return k.kind }
func (k kindSink) Configured() bool                                 { return true }
func (k kindSink) Ready(context.Context) bool                       { return true }
func (k kindSink) Send(context.Context, model.Event) error          { return nil }
func (k kindSink) SendHistory(context.Context, []model.Event) error { return nil }
func (k kindSink) queued(t *testing.T, st *store.Store) []*store.OutboxRow {
	return drainQueue(t, st, k.name)
}

func drainQueue(t *testing.T, st *store.Store, sink string) []*store.OutboxRow {
	t.Helper()
	var out []*store.OutboxRow
	for {
		row, err := st.NextOutbox(context.Background(), sink)
		if err != nil {
			t.Fatal(err)
		}
		if row == nil {
			return out
		}
		out = append(out, row)
		st.FinishOutbox(context.Background(), row.ID, "done", "")
	}
}

func watchingEngine(t *testing.T, cfg *config.Config, all ...sinks.Sink) (*Engine, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if cfg.WatchedPercent == 0 {
		cfg.WatchedPercent = 80
	}
	return New(context.Background(), cfg, st, nil, all, slog.New(slog.NewTextHandler(io.Discard, nil))), st
}

func TestRateTitleQueuesForRatingServices(t *testing.T) {
	ctx := context.Background()
	trakt, simkl := kindSink{"trakt", "trakt"}, kindSink{"simkl", "simkl"}
	e, st := watchingEngine(t, &config.Config{}, trakt, simkl)
	movie := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	ep := model.Media{Kind: model.Episode, ShowTitle: "Andor", Season: 1, Episode: 1, Title: "Kassa", ShowIDs: model.IDs{TVDB: 1}}
	track := model.Media{Kind: model.Track, ShowTitle: "Band", Album: "LP", Title: "Song"}
	for _, m := range []*model.Media{&movie, &ep, &track} {
		st.UpsertMedia(ctx, m)
	}

	sent, err := e.RateTitle(ctx, movie.ID, "sam", 8.3)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(sent, ",") != "Trakt,Simkl" {
		t.Errorf("a movie rating goes to Trakt and Simkl, got %v", sent)
	}
	if r := st.Rating(ctx, movie.ID, "sam"); r != 8.5 {
		t.Errorf("ratings are kept in half steps: %v", r)
	}
	rows := trakt.queued(t, st)
	if len(rows) != 1 || rows[0].Action != model.ActRate {
		t.Fatalf("Trakt should get one rating: %+v", rows)
	}
	var ev model.Event
	json.Unmarshal(rows[0].Payload, &ev)
	if ev.Rating != 8.5 || ev.Source != webRatingSource || ev.User != "sam" {
		t.Errorf("queued rating: %+v", ev)
	}
	if len(simkl.queued(t, st)) != 1 {
		t.Error("Simkl takes the movie rating")
	}
	got, _ := st.MediaRatings(ctx, movie.ID)
	if len(got) != 1 || ratedFromFamily(got[0].Source) != "manual" {
		t.Errorf("stored rating should say it came from this app: %+v", got)
	}

	// The same rating again is not news.
	e.RateTitle(ctx, movie.ID, "sam", 8.5)
	if len(trakt.queued(t, st)) != 0 {
		t.Error("an unchanged rating must not be sent again")
	}

	// Episodes: Trakt yes, Simkl no (it rates whole shows).
	if sent, _ := e.RateTitle(ctx, ep.ID, "sam", 7); strings.Join(sent, ",") != "Trakt" {
		t.Errorf("episode rating targets: %v", sent)
	}

	// Clearing is kept here only.
	if sent, _ := e.RateTitle(ctx, movie.ID, "sam", 0); sent != nil || st.Rating(ctx, movie.ID, "sam") != 0 {
		t.Error("clearing removes the rating here and names no service")
	}

	for _, bad := range []float64{-1, 11} {
		if _, err := e.RateTitle(ctx, movie.ID, "sam", bad); err == nil {
			t.Errorf("rating %v must be refused", bad)
		}
	}
	if _, err := e.RateTitle(ctx, track.ID, "sam", 5); err != ErrNotRateable {
		t.Errorf("tracks can't be rated here: %v", err)
	}
}

func ratedFromFamily(source string) string {
	f, _, _ := strings.Cut(source, "-")
	return f
}

func TestRateTitlePrivateStaysHere(t *testing.T) {
	ctx := context.Background()
	trakt := kindSink{"trakt", "trakt"}
	e, st := watchingEngine(t, &config.Config{}, trakt)
	m := model.Media{Kind: model.Movie, Title: "Private One"}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "sam", time.Now(), "plex", "", true)
	if sent, err := e.RateTitle(ctx, m.ID, "sam", 9); err != nil || sent != nil {
		t.Fatalf("private: %v %v", sent, err)
	}
	if len(trakt.queued(t, st)) != 0 {
		t.Error("a title from a private library is never sent out")
	}
	if st.Rating(ctx, m.ID, "sam") != 9 {
		t.Error("but it is kept here")
	}
}

func TestCheckIns(t *testing.T) {
	ctx := context.Background()
	trakt := kindSink{"trakt", "trakt"}
	e, st := watchingEngine(t, &config.Config{}, trakt)
	movie := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, DurationS: 170 * 60}
	ep := model.Media{Kind: model.Episode, ShowTitle: "Andor", Season: 1, Episode: 1, Title: "Kassa"}
	st.UpsertMedia(ctx, &movie)
	st.UpsertMedia(ctx, &ep)

	c, err := e.CheckIn(ctx, movie.ID, "sam")
	if err != nil {
		t.Fatal(err)
	}
	if c.EndsAt-c.StartedAt != 170*60 {
		t.Errorf("a check-in lasts the running time: %d", c.EndsAt-c.StartedAt)
	}
	np, _ := st.NowPlaying(ctx)
	if len(np) != 1 || np[0].Source != checkinSource || np[0].Player != checkinPlayer {
		t.Fatalf("a check-in shows on Now playing: %+v", np)
	}
	if rows := trakt.queued(t, st); len(rows) != 1 || rows[0].Action != model.ActStart {
		t.Fatalf("Trakt hears it started: %+v", rows)
	}
	if again, _ := e.CheckIn(ctx, movie.ID, "sam"); again.ID != c.ID {
		t.Error("checking in to the same title again keeps the one check-in")
	}

	// A new check-in cancels the old one, with no play.
	c2, err := e.CheckIn(ctx, ep.ID, "sam")
	if err != nil {
		t.Fatal(err)
	}
	if c2.EndsAt-c2.StartedAt != 45*60 {
		t.Errorf("an episode with no running time defaults to 45 minutes: %d", c2.EndsAt-c2.StartedAt)
	}
	open, _ := st.OpenCheckins(ctx, "sam")
	if len(open) != 1 || open[0].ID != c2.ID {
		t.Fatalf("only the new check-in is open: %+v", open)
	}
	if st.HasPlay(ctx, movie.ID, "sam") {
		t.Error("a cancelled check-in adds no play")
	}
	trakt.queued(t, st)

	// Finished early: a play now.
	if ok, err := e.FinishCheckIn(ctx, c2.ID, time.Time{}); !ok || err != nil {
		t.Fatalf("finish: %v %v", ok, err)
	}
	if !st.HasPlay(ctx, ep.ID, "sam") {
		t.Error("finishing records a play")
	}
	if rows := trakt.queued(t, st); len(rows) != 1 || rows[0].Action != model.ActWatched {
		t.Errorf("Trakt hears it was watched: %+v", rows)
	}
	if ok, _ := e.FinishCheckIn(ctx, c2.ID, time.Time{}); ok {
		t.Error("a check-in is finished once")
	}

	// Left to run out: recorded at its end time by the background step.
	start := time.Now().Add(-4 * time.Hour)
	id, _ := st.AddCheckin(ctx, movie.ID, "kim", start, start.Add(2*time.Hour))
	if n, err := e.FinishDueCheckIns(ctx); n != 1 || err != nil {
		t.Fatalf("due: %d %v", n, err)
	}
	plays, _ := st.MediaPlays(ctx, movie.ID, "kim")
	if len(plays) != 1 || plays[0].WatchedAt != start.Add(2*time.Hour).Unix() || plays[0].Source != checkinSource {
		t.Fatalf("kim's play: %+v", plays)
	}
	if c, _ := st.GetCheckin(ctx, id); c.State != "done" {
		t.Error("the due check-in is closed")
	}

	// Cancel: off Now playing, nothing recorded.
	c3, _ := e.CheckIn(ctx, movie.ID, "sam")
	if err := e.CancelCheckIn(ctx, c3.ID); err != nil {
		t.Fatal(err)
	}
	for _, r := range func() []store.NowPlayingRow { np, _ := st.NowPlaying(ctx); return np }() {
		if r.User == "sam" && r.Media.ID == movie.ID {
			t.Error("a cancelled check-in leaves Now playing")
		}
	}
	if st.HasPlay(ctx, movie.ID, "sam") {
		t.Error("cancel adds no play")
	}
}

func TestCalendar(t *testing.T) {
	now := time.Now()
	iso := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	var methods []string
	arr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		switch {
		case r.URL.Path == "/api/v3/calendar" && r.Header.Get("X-Api-Key") == "sonarr-key":
			fmt.Fprintf(w, `[{"seasonNumber":2,"episodeNumber":6,"title":"The Next One","airDateUtc":%q,"hasFile":false,"series":{"title":"Andor"}},
				{"seasonNumber":2,"episodeNumber":7,"title":"Too Late","airDateUtc":%q,"hasFile":false,"series":{"title":"Andor"}}]`,
				iso(48*time.Hour), iso(40*24*time.Hour))
		case r.URL.Path == "/api/v3/calendar":
			fmt.Fprintf(w, `[{"title":"Dune: Part Three","year":2026,"hasFile":false,"inCinemas":%q,"digitalRelease":%q,"physicalRelease":%q}]`,
				iso(3*24*time.Hour), iso(20*24*time.Hour), iso(60*24*time.Hour))
		default:
			http.NotFound(w, r)
		}
	}))
	defer arr.Close()
	cfg := &config.Config{Arr: []config.ArrInstance{
		{Kind: "sonarr", Name: "sonarr", URL: arr.URL, APIKey: "sonarr-key"},
		{Kind: "radarr", Name: "radarr", URL: arr.URL, APIKey: "radarr-key"},
		{Kind: "radarr", Name: "adult", URL: "http://localhost:1", APIKey: "x", Adult: true},
	}}
	e, _ := watchingEngine(t, cfg)
	cal := e.Calendar(context.Background(), now, now.Add(30*24*time.Hour))
	if cal.Problem != "" || cal.NoArr {
		t.Fatalf("calendar: %+v", cal)
	}
	var got []string
	for _, it := range cal.Items {
		got = append(got, it.Title+"|"+it.What)
	}
	want := "Andor|airs,Dune: Part Three|in cinemas,Dune: Part Three|digital release"
	if strings.Join(got, ",") != want {
		t.Errorf("items in the window, oldest first:\n got %s\nwant %s", strings.Join(got, ","), want)
	}
	for _, m := range methods {
		if m != http.MethodGet {
			t.Errorf("the calendar only reads: %s", m)
		}
	}
	// Kept for a while: no second round of requests.
	n := len(methods)
	e.Calendar(context.Background(), now, now.Add(30*24*time.Hour))
	if len(methods) != n {
		t.Error("a second look within minutes should use what was fetched")
	}

	none, _ := watchingEngine(t, &config.Config{})
	if c := none.Calendar(context.Background(), now, now.Add(time.Hour)); !c.NoArr {
		t.Error("with no Sonarr or Radarr the calendar says so")
	}
}
