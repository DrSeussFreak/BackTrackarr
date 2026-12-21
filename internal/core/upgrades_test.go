package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// upArr is enough of Sonarr or Radarr for upgrades.
type upArr struct {
	mu       sync.Mutex
	formats  []map[string]any
	profiles []map[string]any
	commands []string
	monitor  []string
	nextID   int
}

func (f *upArr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	var in map[string]any
	_ = json.Unmarshal(body, &in)
	p := strings.TrimPrefix(r.URL.Path, "/api/v3")
	out := any(nil)
	switch {
	case r.Method == "GET" && p == "/customformat":
		out = f.formats
	case r.Method == "POST" && p == "/customformat":
		f.nextID++
		in["id"] = float64(f.nextID)
		f.formats = append(f.formats, in)
		out = in
	case r.Method == "PUT" && strings.HasPrefix(p, "/customformat/"):
		for i, x := range f.formats {
			if jsonInt(x["id"]) == jsonInt(in["id"]) {
				f.formats[i] = in
			}
		}
		out = in
	case r.Method == "GET" && p == "/qualityprofile":
		out = f.profiles
	case r.Method == "PUT" && strings.HasPrefix(p, "/qualityprofile/"):
		for i, x := range f.profiles {
			if jsonInt(x["id"]) == jsonInt(in["id"]) {
				f.profiles[i] = in
			}
		}
	case r.Method == "GET" && p == "/series":
		out = []map[string]any{{"id": 7, "title": "Animal Control", "year": 2023}}
	case r.Method == "GET" && p == "/movie":
		out = []map[string]any{{"id": 9, "title": "Heat", "year": 1995}}
	case r.Method == "GET" && p == "/episode":
		out = []map[string]any{{"id": 701, "seasonNumber": 5, "episodeNumber": 10}, {"id": 702, "seasonNumber": 5, "episodeNumber": 11}}
	case r.Method == "POST" && p == "/command":
		f.commands = append(f.commands, string(body))
	case r.Method == "PUT" && (p == "/episode/monitor" || p == "/movie/editor"):
		f.monitor = append(f.monitor, p+" "+string(body))
	default:
		w.WriteHeader(404)
		return
	}
	if out != nil {
		json.NewEncoder(w).Encode(out)
	}
}

func upgradeEngine(t *testing.T) (*Engine, *upArr, *upArr, *fakePlex) {
	son := &upArr{profiles: []map[string]any{{"id": 1, "name": "HD", "upgradeAllowed": false, "cutoffFormatScore": 0, "formatItems": []any{map[string]any{"format": 99, "score": 5}}}}}
	rad := &upArr{profiles: []map[string]any{{"id": 4, "name": "Any", "formatItems": []any{}}}}
	s1, s2 := httptest.NewServer(son), httptest.NewServer(rad)
	t.Cleanup(s1.Close)
	t.Cleanup(s2.Close)
	px := newFakePlex("srvA")
	e, _, _ := testEngine(t, px, &config.Config{Arr: []config.ArrInstance{
		{Kind: "sonarr", Name: "sonarr", URL: s1.URL, APIKey: "k"},
		{Kind: "radarr", Name: "radarr", URL: s2.URL, APIKey: "k"},
	}})
	return e, son, rad, px
}

func TestPreferGroupsScoresEveryProfile(t *testing.T) {
	ctx := context.Background()
	e, son, _, _ := upgradeEngine(t)
	lines := e.PreferGroups(ctx)
	if len(lines) != 2 || !strings.Contains(lines[0], "done") || !strings.Contains(lines[1], "done") {
		t.Fatal(lines)
	}
	if len(son.formats) != 3 || son.formats[0]["name"] != "BackTrackarr: PSA" {
		t.Fatalf("formats: %v", son.formats)
	}
	p := son.profiles[0]
	if p["upgradeAllowed"] != true || jsonInt(p["cutoffFormatScore"]) != 300 {
		t.Fatalf("profile: %v", p)
	}
	scores := map[int]int{}
	for _, it := range p["formatItems"].([]any) {
		m := it.(map[string]any)
		scores[jsonInt(m["format"])] = jsonInt(m["score"])
	}
	if scores[99] != 5 || scores[1] != 300 || scores[2] != 200 || scores[3] != 100 {
		t.Fatalf("scores: %v", scores)
	}
	// Again, with Ivy taken off: no new formats, and Ivy scores 0.
	e.SetUpgradeSettings(ctx, UpgradeSettings{Groups: []string{"PSA", "NeoNoir"}})
	e.PreferGroups(ctx)
	if len(son.formats) != 3 {
		t.Fatal("formats were duplicated")
	}
	for _, it := range son.profiles[0]["formatItems"].([]any) {
		m := it.(map[string]any)
		if jsonInt(m["format"]) == 3 && jsonInt(m["score"]) != 0 {
			t.Fatal("a group off the list should score 0")
		}
		if jsonInt(m["format"]) == 1 && jsonInt(m["score"]) != 200 {
			t.Fatal("PSA should now score 200")
		}
	}
}

func TestSearchButtons(t *testing.T) {
	ctx := context.Background()
	e, son, rad, _ := upgradeEngine(t)
	for _, tc := range []struct {
		t    SearchTarget
		want string
		arr  *upArr
	}{
		{SearchTarget{Kind: "show", Title: "animal control"}, `"SeriesSearch"`, son},
		{SearchTarget{Kind: "show", Title: "Animal Control", Season: 5}, `"seasonNumber":5`, son},
		{SearchTarget{Kind: "show", Title: "Animal Control", Season: 5, Episode: 11}, `"episodeIds":[702]`, son},
		{SearchTarget{Kind: "movie", Title: "Heat", Year: 1995}, `"MoviesSearch"`, rad},
	} {
		if _, err := e.SearchReleases(ctx, tc.t); err != nil {
			t.Fatal(err)
		}
		if last := tc.arr.commands[len(tc.arr.commands)-1]; !strings.Contains(last, tc.want) {
			t.Errorf("%+v: %s", tc.t, last)
		}
	}
	if _, err := e.SearchReleases(ctx, SearchTarget{Kind: "movie", Title: "Ronin"}); err == nil {
		t.Fatal("a title in no Radarr should say so")
	}
}

func TestNewDownloadsAreUpgradedButNeverWhileWatched(t *testing.T) {
	ctx := context.Background()
	e, son, rad, px := upgradeEngine(t)
	e.SetUpgradeSettings(ctx, UpgradeSettings{On: true, Groups: DefaultUpgradeGroups})
	ep := func(group string, upgrade bool) []byte {
		b, _ := json.Marshal(map[string]any{"eventType": "Download", "isUpgrade": upgrade,
			"series":      map[string]any{"title": "Animal Control", "year": 2023},
			"episodes":    []any{map[string]any{"id": 701, "seasonNumber": 5, "episodeNumber": 10}},
			"episodeFile": map[string]any{"releaseGroup": group}})
		return b
	}
	// Someone is watching it: the search waits.
	px.mu.Lock() // the app polls the fake Plex in the background
	px.sessions = []any{map[string]any{"type": "episode", "grandparentTitle": "Animal Control", "parentIndex": 5, "index": 10, "title": "x"}}
	px.mu.Unlock()
	e.upgradeAfterImport(ctx, "sonarr", ep("NTb", false))
	e.RunPendingUpgrades(ctx)
	if len(son.commands) != 0 || e.PendingUpgradeCount(ctx) != 1 {
		t.Fatalf("searched while watched: %v", son.commands)
	}
	// They stop: it searches, once.
	px.mu.Lock()
	px.sessions = nil
	px.mu.Unlock()
	e.RunPendingUpgrades(ctx)
	e.RunPendingUpgrades(ctx)
	if len(son.commands) != 1 || !strings.Contains(son.commands[0], `"episodeIds":[701]`) || e.PendingUpgradeCount(ctx) != 0 {
		t.Fatalf("after: %v", son.commands)
	}
	// An upgrade from Sonarr itself isn't searched again; NeoNoir isn't the best.
	e.upgradeAfterImport(ctx, "sonarr", ep("NeoNoir", true))
	if e.PendingUpgradeCount(ctx) != 0 || len(son.monitor) != 0 {
		t.Fatal("an upgrade should be left to Sonarr")
	}
	// PSA arrives: unmonitored, never marked unwatched.
	e.upgradeAfterImport(ctx, "sonarr", ep("psa", true))
	if len(son.monitor) != 1 || !strings.Contains(son.monitor[0], `"monitored":false`) || !strings.Contains(son.monitor[0], "701") {
		t.Fatalf("unmonitor: %v", son.monitor)
	}
	// Radarr: a movie from PSA is unmonitored too.
	mv, _ := json.Marshal(map[string]any{"eventType": "Download", "movie": map[string]any{"id": 9, "title": "Heat", "year": 1995}, "movieFile": map[string]any{"releaseGroup": "PSA"}})
	e.upgradeAfterImport(ctx, "radarr", mv)
	if len(rad.monitor) != 1 || !strings.Contains(rad.monitor[0], "/movie/editor") {
		t.Fatalf("radarr: %v", rad.monitor)
	}
	// Off: new downloads aren't searched.
	e.SetUpgradeSettings(ctx, UpgradeSettings{On: false, Groups: DefaultUpgradeGroups})
	e.upgradeAfterImport(ctx, "sonarr", ep("NTb", false))
	if e.PendingUpgradeCount(ctx) != 0 {
		t.Fatal("off means off")
	}
}

func TestSearchAllAsksEveryInstance(t *testing.T) {
	e, son, rad, _ := upgradeEngine(t)
	lines := e.SearchAll(context.Background())
	if len(lines) != 2 || !strings.Contains(lines[0], "searching") {
		t.Fatal(lines)
	}
	all := strings.Join(son.commands, " ") + " | " + strings.Join(rad.commands, " ")
	for _, want := range []string{"MissingEpisodeSearch", "CutoffUnmetEpisodeSearch", "MissingMoviesSearch", "CutoffUnmetMoviesSearch"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %s: %s", want, all)
		}
	}
}
