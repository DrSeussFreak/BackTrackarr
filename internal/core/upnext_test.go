package core

import (
	"context"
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
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestContinueWatching(t *testing.T) {
	now := time.Now()
	iso := func(d time.Duration) string { return now.Add(d).UTC().Format(time.RFC3339) }
	arr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("Continue watching must only read: %s %s", r.Method, r.URL.Path)
		}
		switch {
		case r.URL.Path == "/api/v3/calendar" && r.Header.Get("X-Api-Key") == "sonarr-key":
			fmt.Fprintf(w, `[{"seasonNumber":2,"episodeNumber":6,"title":"The Next One","airDateUtc":%q,"hasFile":false,"series":{"title":"Andor"}},
				{"seasonNumber":2,"episodeNumber":5,"title":"Already Here","airDateUtc":%q,"hasFile":true,"series":{"title":"Andor"}},
				{"seasonNumber":1,"episodeNumber":1,"title":"TBA","airDateUtc":%q,"hasFile":false,"series":{"title":"New Show"}}]`,
				iso(48*time.Hour), iso(-3*time.Hour), iso(5*24*time.Hour))
		case r.URL.Path == "/api/v3/calendar":
			fmt.Fprintf(w, `[{"title":"Dune: Part Three","year":2026,"hasFile":false,"inCinemas":%q,"digitalRelease":%q},
				{"title":"Got It Already","year":2026,"hasFile":true,"inCinemas":%q}]`, iso(-30*24*time.Hour), iso(20*24*time.Hour), iso(3*24*time.Hour))
		default:
			io.WriteString(w, `[]`)
		}
	}))
	defer arr.Close()
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	cfg := &config.Config{Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: arr.URL, APIKey: "sonarr-key"}, {Kind: "radarr", Name: "radarr", URL: arr.URL, APIKey: "radarr-key"}}}
	e := New(ctx, cfg, st, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// Plex has Andor season 1 episodes 1-4 and a special; Old Show 1-2; Ghost Show has nothing.
	plexEp := func(show string, season, ep int) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,grandparent_title,parent_idx,idx,added_at,seen_at)
			VALUES('srv',?, '2','TV','episode',?,?,?,?,?,1)`, fmt.Sprintf("%s-%d-%d", show, season, ep), fmt.Sprintf("%s %dx%d", show, season, ep), show, season, ep, now.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	for ep := 1; ep <= 4; ep++ {
		plexEp("Andor", 1, ep)
	}
	plexEp("Andor", 0, 1)
	plexEp("Old Show", 1, 1)
	plexEp("Old Show", 1, 2)
	plexEp("Finished", 1, 1)
	watch := func(user, show string, season, ep int, ago time.Duration) {
		t.Helper()
		m := model.Media{Kind: model.Episode, Title: "x", ShowTitle: show, Season: season, Episode: ep}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		st.RecordPlay(ctx, m.ID, user, now.Add(-ago), "test", "", false)
	}
	watch("sam", "Andor", 1, 2, 2*time.Hour)         // skipped episode 1, watched 2: next is 3
	watch("sam", "Old Show", 1, 1, 400*24*time.Hour) // over six months ago: dropped
	watch("sam", "Finished", 1, 1, 5*time.Hour)      // caught up
	watch("sam", "Ghost Show", 1, 1, time.Hour)      // not in Plex
	watch("alex", "Old Show", 1, 1, 3*time.Hour)
	// Deleted after watching: episodes 1 and 2 are gone from Plex, 3 has just arrived.
	plexEp("Tidy Show", 1, 3)
	watch("jo", "Tidy Show", 1, 1, 30*time.Hour)
	watch("jo", "Tidy Show", 1, 2, 4*time.Hour)

	// Radarr: the Heat trilogy (1 watched, 2 here, 3 not downloaded), a pair nobody started, and a loner.
	movie := func(id int64, title string, year, tmdb int, hasFile bool, series int, name string) {
		t.Helper()
		data := fmt.Sprintf(`{"hasFile":%v,"collection":{"tmdbId":%d,"title":%q}}`, hasFile, series, name)
		if series == 0 {
			data = fmt.Sprintf(`{"hasFile":%v}`, hasFile)
		}
		if _, err := st.SaveArrItem(ctx, store.ArrItem{Instance: "radarr", ArrID: id, Kind: "movie", Title: title, Year: year, TMDB: tmdb, Data: []byte(data)}); err != nil {
			t.Fatal(err)
		}
	}
	// Radarr shouts the name; the record made from Plex has it as people write it.
	movie(1, "Heat", 1995, 101, true, 9, "Heat Collection")
	movie(2, "HEAT 2", 1999, 102, true, 9, "Heat Collection")
	st.UpsertMedia(ctx, &model.Media{Kind: model.Movie, Title: "Heat 2", Year: 1999, IDs: model.IDs{TMDB: 102}})
	movie(3, "Heat 3", 2004, 103, false, 9, "Heat Collection")
	movie(4, "Before Heat", 1990, 104, true, 9, "Heat Collection")
	movie(5, "Other One", 2001, 201, true, 8, "Other Collection")
	movie(6, "Other Two", 2003, 202, true, 8, "Other Collection")
	movie(7, "Loner", 2010, 301, true, 0, "")
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 101}}
	st.UpsertMedia(ctx, &m)
	st.RecordPlay(ctx, m.ID, "sam", now.Add(-24*time.Hour), "test", "", false)

	got, err := e.UpNext(ctx, "sam")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Episodes) != 1 || got.Episodes[0].Show != "Andor" || got.Episodes[0].Season != 1 || got.Episodes[0].Episode != 3 || got.Episodes[0].More != 1 {
		t.Fatalf("episodes: %+v", got.Episodes)
	}
	if len(got.Movies) != 1 || got.Movies[0].Title != "Heat 2" || got.Movies[0].Kind != "sequel" || got.Movies[0].After != "Heat" || got.Movies[0].Series != "Heat Collection" {
		t.Fatalf("movies: %+v", got.Movies)
	}
	// Someone else's list is their own.
	if a, _ := e.UpNext(ctx, "alex"); len(a.Episodes) != 1 || a.Episodes[0].Show != "Old Show" || a.Episodes[0].Episode != 2 || len(a.Movies) != 0 {
		t.Fatalf("alex: %+v %+v", a.Episodes, a.Movies)
	}
	if j, _ := e.UpNext(ctx, "jo"); len(j.Episodes) != 1 || j.Episodes[0].Show != "Tidy Show" || j.Episodes[0].Episode != 3 {
		t.Fatalf("watched episodes deleted from Plex: %+v", j.Episodes)
	}
	// Coming soon arrives behind the page.
	deadline := time.Now().Add(5 * time.Second)
	for got.SoonPending && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		got, _ = e.UpNext(ctx, "sam")
	}
	var lines []string
	for _, s := range got.Soon {
		lines = append(lines, s.Kind+"|"+s.Title+"|"+s.Detail+"|"+s.What)
	}
	// The episode that aired three hours ago and is here stays: sam hasn't seen it.
	want := "episode|Andor|S02E05 · Already Here|airs,episode|Andor|S02E06 · The Next One|airs,episode|New Show|S01E01|airs,movie|Dune: Part Three|2026|digital release"
	if strings.Join(lines, ",") != want || got.SoonProblem != "" {
		t.Fatalf("coming soon:\n got %s\nwant %s\n(%s)", strings.Join(lines, ","), want, got.SoonProblem)
	}
	// Once sam watches the aired one, it leaves their list.
	watch("sam", "Andor", 2, 5, time.Minute)
	if got, _ = e.UpNext(ctx, "sam"); len(got.Soon) != 3 || got.Soon[0].Detail != "S02E06 · The Next One" {
		t.Fatalf("after watching the aired episode: %+v", got.Soon)
	}
	// Once the sequel is watched, the prequel that is here comes up; Heat 3 has no file.
	m2 := model.Media{Kind: model.Movie, Title: "Heat 2", Year: 1999, IDs: model.IDs{TMDB: 102}}
	st.UpsertMedia(ctx, &m2)
	st.RecordPlay(ctx, m2.ID, "sam", now, "test", "", false)
	e.next.mu.Lock()
	e.next.people = nil
	e.next.mu.Unlock()
	if got, _ = e.UpNext(ctx, "sam"); len(got.Movies) != 1 || got.Movies[0].Title != "Before Heat" || got.Movies[0].Kind != "prequel" || got.Movies[0].After != "Heat 2" {
		t.Fatalf("after the sequel: %+v", got.Movies)
	}
	// Dropping a show stops its reminders for that person only, at once.
	if err := st.DropShow(ctx, "sam", "andor"); err != nil {
		t.Fatal(err)
	}
	countAndor := func(u *UpNext) (eps, soon int) {
		for _, ep := range u.Episodes {
			if ep.Show == "Andor" {
				eps++
			}
		}
		for _, s := range u.Soon {
			if s.Title == "Andor" {
				soon++
			}
		}
		return
	}
	got, _ = e.UpNext(ctx, "sam")
	if eps, soon := countAndor(got); eps != 0 || soon != 0 || len(got.Soon) != 2 {
		t.Fatalf("dropped Andor still reminds sam: %d episodes, %d coming soon (%+v)", eps, soon, got.Soon)
	}
	if a, _ := e.UpNext(ctx, "alex"); len(a.Episodes) != 1 {
		t.Fatalf("sam's drop changed alex's list: %+v", a.Episodes)
	}
	// Watching it again is recorded, but it stays dropped.
	watch("sam", "Andor", 1, 3, time.Minute)
	if !st.IsDropped(ctx, "sam", "Andor") {
		t.Fatal("watching a dropped show must not undrop it")
	}
	if eps, _ := countAndor(got); eps != 0 {
		t.Fatal("still dropped after a rewatch")
	}
	// Undrop brings it back.
	st.UndropShow(ctx, "sam", "Andor")
	if _, soon := countAndor(mustUpNext(t, e, "sam")); soon == 0 {
		t.Fatal("undropped Andor should be back in coming soon")
	}
}

func mustUpNext(t *testing.T, e *Engine, user string) *UpNext {
	t.Helper()
	u, err := e.UpNext(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestPartTitles(t *testing.T) {
	for in, want := range map[string]string{
		"All Good Things... (2)":          "all good things...",
		"All Good Things...":              "all good things...",
		"The Best of Both Worlds, Part 2": "the best of both worlds",
		"Chain of Command: Part II":       "chain of command",
		"Unification (Part 1)":            "unification",
		"Part 2":                          "",
		"Emergence":                       "emergence",
	} {
		if got := partTitle(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
