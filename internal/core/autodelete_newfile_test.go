package core

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A special added to Plex since the last archive refresh, of a show whose
// older history was imported, is played and has an auto-delete rule set
// while it plays. Auto-delete and the episode's page must know the file at
// once, not only after the next hourly refresh of the archive.
func TestNewFilePlayedBeforeTheArchiveRefresh(t *testing.T) {
	ctx := context.Background()
	const show = "Quiz Night Does Maths"
	sonarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/episode":
			eps := []map[string]any{}
			for n := 1; n <= 27; n++ {
				eps = append(eps, map[string]any{"id": n, "seasonNumber": 0, "episodeNumber": n, "episodeFileId": 0, "hasFile": false})
			}
			eps[26]["episodeFileId"], eps[26]["hasFile"] = 2700, true
			json.NewEncoder(w).Encode(eps)
		case "/api/v3/episodefile":
			io.WriteString(w, `[{"id":2700,"path":"/tv/Quiz Night Does Maths/Specials/S00E27.mkv"}]`)
		case "/api/v3/tag":
			io.WriteString(w, `[]`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	defer sonarr.Close()
	f := newFakePlex("srvA")
	f.add(map[string]any{"ratingKey": "500", "type": "show", "title": show, "year": 2013, "guid": "plex://show/quiz",
		"Guid": []any{map[string]any{"id": "tvdb://900100"}, map[string]any{"id": "tmdb://800200"}}})
	newEp := map[string]any{"ratingKey": "888", "type": "episode", "title": "Winter Special 2026", "index": 27, "parentIndex": 0, "year": 2026,
		"guid": "plex://episode/new27", "grandparentTitle": show, "grandparentRatingKey": "500", "librarySectionID": 2, "librarySectionTitle": "TV",
		"duration": 3600000, "originallyAvailableAt": "2026-12-24",
		"Guid":  []any{map[string]any{"id": "tmdb://7000027"}, map[string]any{"id": "tvdb://9000027"}},
		"Media": []any{map[string]any{"Part": []any{map[string]any{"file": "/data/tv/Quiz Night Does Maths/Specials/S00E27.mkv"}}}}}
	f.add(newEp)
	cfg := &config.Config{}
	e, st, _ := testEngine(t, f, cfg)
	cfg.Arr = []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: sonarr.URL, APIKey: "k"}}
	if _, err := st.SaveArrItem(ctx, store.ArrItem{Instance: "sonarr", ArrID: 44, Kind: "series", Title: show, Year: 2013, TVDB: 900100, TMDB: 800200, Data: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	// Older specials, as an import from another tracker leaves them.
	for n := 1; n <= 26; n++ {
		m := model.Media{Kind: model.Episode, Title: fmt.Sprintf("Episode %d", n), Year: 2013, ShowTitle: show, Season: 0, Episode: n, ShowIDs: model.IDs{TVDB: 900100, TMDB: 800200}}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		st.RecordPlay(ctx, m.ID, "alice", time.Now().AddDate(-2, 0, n), "simkl-import", "", false)
	}
	// The archive knows the show, not the file that arrived an hour ago.
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,year,guid,data,seen_at) VALUES('srvA','500','2','TV','show',?,2013,'plex://show/quiz',?,1)`,
		show, packForTest(t, `{"ratingKey":"500","Guid":[{"id":"tvdb://900100"},{"id":"tmdb://800200"}]}`))
	if err := e.SetAutoDelete(ctx, true); err != nil {
		t.Fatal(err)
	}
	hook := func(event string, offset int64) {
		t.Helper()
		md := map[string]any{"viewOffset": offset}
		for k, v := range newEp {
			md[k] = v
		}
		raw, _ := json.Marshal(map[string]any{"event": event, "owner": true, "Account": map[string]any{"id": 1, "title": "alice"},
			"Player": map[string]any{"title": "TV"}, "Metadata": md})
		if err := e.HandlePlexWebhook(ctx, raw); err != nil {
			t.Fatal(err)
		}
	}

	hook("media.play", 60000)
	np, _ := st.NowPlaying(ctx)
	if len(np) != 1 || np[0].Media.Title != "Winter Special 2026" || np[0].Media.Year != 2026 || np[0].Media.Episode != 27 {
		t.Fatalf("playing now should be the new special: %+v", np)
	}
	if info := e.EpisodeInfo(ctx, np[0].Media); info.Plex.Key != "888" || info.Released != "2026-12-24" {
		t.Fatalf("the episode's page should have Plex's own details while it plays: %+v", info)
	}
	if err := st.SetDeleteKeepLast(ctx, "sonarr", 44, 5); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveDeleteRuleWhole(ctx, "sonarr", 44, []string{"alice"}, true, false, 60); err != nil {
		t.Fatal(err)
	}
	newEp["viewCount"] = 1
	hook("media.scrobble", 3400000)
	hook("media.stop", 3590000)

	prev, err := e.PreviewDeletes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if itemsOf(prev.Waiting) != "map[S00E27:true]" || len(prev.Skipped) != 0 || len(prev.Ready) != 0 {
		t.Fatalf("watched a minute ago: it should be waiting its hour, not held back: waiting %+v, skipped %+v, ready %+v", prev.Waiting, prev.Skipped, prev.Ready)
	}
	rule, err := st.DeleteRuleOf(ctx, "sonarr", 44)
	if err != nil {
		t.Fatal(err)
	}
	if w, err := e.TitleWaiting(ctx, rule); err != nil || itemsOf(w) != "map[S00E27:true]" {
		t.Fatalf("the title's own waiting list (what Frontarr shows): %+v %v", w, err)
	}
}

// The same through the session check (no webhook), and an item Plex has
// since matched to something else is read again.
func TestPlayedItemJoinsTheArchive(t *testing.T) {
	ctx := context.Background()
	f := newFakePlex("srvA")
	f.add(map[string]any{"ratingKey": "500", "type": "show", "title": "Quiz Night Does Maths", "Guid": []any{map[string]any{"id": "tvdb://900100"}}})
	f.add(map[string]any{"ratingKey": "889", "type": "episode", "title": "Summer Special", "index": 28, "parentIndex": 0, "guid": "plex://episode/new28",
		"grandparentTitle": "Quiz Night Does Maths", "grandparentRatingKey": "500", "librarySectionID": 2, "librarySectionTitle": "TV"})
	e, st, _ := testEngine(t, f, nil)
	md := plex.Metadata{RatingKey: "889", Type: "episode", Title: "Summer Special", Index: 28, GUID: "plex://episode/new28",
		GrandparentTitle: "Quiz Night Does Maths", GrandparentRatingKey: "500"}
	archived := func() (title, guid, section string) {
		st.DB.QueryRow(`SELECT COALESCE(title,''), COALESCE(guid,''), COALESCE(section_title,'') FROM plex_items WHERE rating_key='889' AND deleted_at IS NULL`).Scan(&title, &guid, &section)
		return
	}
	if _, ok, err := e.Resolve(ctx, &md); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if title, guid, section := archived(); title != "Summer Special" || guid != "plex://episode/new28" || section != "TV" {
		t.Fatalf("not archived when played: %q %q %q", title, guid, section)
	}
	// Known and unchanged: left as it is, even if Plex's copy differs.
	f.items["889"]["title"] = "Summer Special (fixed)"
	e.Resolve(ctx, &md)
	if title, _, _ := archived(); title != "Summer Special" {
		t.Fatalf("an item the archive already has was read again: %q", title)
	}
	// Plex matched it to another episode: the archive follows.
	f.items["889"]["guid"] = "plex://episode/other"
	md.GUID = "plex://episode/other"
	e.Resolve(ctx, &md)
	if title, guid, _ := archived(); title != "Summer Special (fixed)" || guid != "plex://episode/other" {
		t.Fatalf("a re-matched item wasn't read again: %q %q", title, guid)
	}
}
