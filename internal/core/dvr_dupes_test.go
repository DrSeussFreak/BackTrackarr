package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// fakeDupePlex is a Plex with a DVR library ("DVR", section 9) and a TV
// library ("TV", section 2). It answers library sections, a show search in
// TV, a show's episodes, item metadata and deletes.
type fakeDupePlex struct {
	mu      sync.Mutex
	items   map[string]string // rating key -> metadata JSON
	tvShow  string            // the show in TV, "" for none
	tvEps   []string          // keys of the TV show's episodes
	deleted []string
}

func (f *fakeDupePlex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	switch {
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/library/metadata/"):
		k := strings.TrimPrefix(p, "/library/metadata/")
		f.deleted = append(f.deleted, k)
		delete(f.items, k)
	case p == "/library/sections":
		io.WriteString(w, `{"MediaContainer":{"Directory":[{"key":"9","type":"show","title":"DVR"},{"key":"2","type":"show","title":"TV"},{"key":"3","type":"movie","title":"Movies"}]}}`)
	case p == "/library/sections/2/all":
		if f.tvShow == "" || !strings.Contains(strings.ToLower(f.tvShow), strings.ToLower(r.URL.Query().Get("title"))) {
			io.WriteString(w, `{"MediaContainer":{"size":0}}`)
			return
		}
		fmt.Fprintf(w, `{"MediaContainer":{"size":1,"Metadata":[{"ratingKey":"tvshow","type":"show","title":%q}]}}`, f.tvShow)
	case strings.HasPrefix(p, "/library/sections/"):
		io.WriteString(w, `{"MediaContainer":{"size":0}}`)
	case p == "/library/metadata/tvshow/allLeaves":
		var parts []string
		for _, k := range f.tvEps {
			if v, ok := f.items[k]; ok {
				parts = append(parts, v)
			}
		}
		fmt.Fprintf(w, `{"MediaContainer":{"size":%d,"Metadata":[%s]}}`, len(parts), strings.Join(parts, ","))
	case strings.HasPrefix(p, "/library/metadata/"):
		var parts []string
		for _, k := range strings.Split(strings.TrimPrefix(p, "/library/metadata/"), ",") {
			if v, ok := f.items[k]; ok {
				parts = append(parts, v)
			}
		}
		if len(parts) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"MediaContainer":{"Metadata":[` + strings.Join(parts, ",") + `]}}`))
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeDupePlex) gone() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deleted...)
}

func episodeJSON(key, show, lib string, season, ep int, aired string, files ...string) string {
	var media []string
	for _, f := range files {
		media = append(media, fmt.Sprintf(`{"Part":[{"file":%q}]}`, f))
	}
	return fmt.Sprintf(`{"ratingKey":%q,"type":"episode","guid":"plex://episode/%s-%d-%d","grandparentTitle":%q,"parentIndex":%d,"index":%d,"originallyAvailableAt":%q,"librarySectionTitle":%q,"Media":[%s]}`,
		key, strings.ToLower(strings.ReplaceAll(show, " ", "")), season, ep, show, season, ep, aired, lib, strings.Join(media, ","))
}

// dupeSetup: Sonarr's Andor (series 5) has files for S01E01 to S01E04 (E03
// and E04 share one). The DVR library holds recordings of E01 and E02; the
// TV library holds Sonarr's E01 only, so E02 hasn't reached Plex yet.
func dupeSetup(t *testing.T, arr http.Handler) (*Engine, *fakeDupePlex) {
	t.Helper()
	if arr == nil {
		arr = &fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/Season 1/Andor - S01E01.mkv"},{"id":20,"path":"/tv/Andor/Season 1/Andor - S01E02.mkv"},
		{"id":30,"path":"/tv/Andor/Season 1/Andor - S01E03.mkv"}]`}
	}
	srv := httptest.NewServer(arr)
	t.Cleanup(srv.Close)
	e, st := deleteEngine(t, srv.URL)
	px := &fakeDupePlex{tvShow: "Andor", tvEps: []string{"k1", "k2"}, items: map[string]string{
		"r1": episodeJSON("r1", "Andor (2022)", "DVR", 1, 1, "2022-09-21", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E01.ts"),
		"r2": episodeJSON("r2", "Andor (2022)", "DVR", 1, 2, "2022-09-21", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E02.ts"),
		"k1": episodeJSON("k1", "Andor", "TV", 1, 1, "2022-09-21", "/data/tv/Andor/Season 1/Andor - S01E01.mkv"),
	}}
	pxs := httptest.NewServer(px)
	t.Cleanup(pxs.Close)
	e.plex = plex.NewClient(pxs.URL, "x")
	st.DB.Exec(`UPDATE arr_items SET path='/tv/Andor' WHERE instance='sonarr' AND arr_id=5`)
	for _, r := range []struct {
		key string
		ep  int
	}{{"r1", 1}, {"r2", 2}} {
		if _, err := st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,grandparent_title,parent_idx,idx,file,seen_at)
			VALUES('srv',?,'9','DVR','episode','x','Andor (2022)',1,?,?,1)`, r.key, r.ep, fmt.Sprintf("/dvr/Andor (2022)/Season 1/Andor (2022) - S01E%02d.ts", r.ep)); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}})
	return e, px
}

func states(ds []DVRDupe) string {
	var out []string
	for _, d := range ds {
		out = append(out, d.PlexKey+":"+d.State)
	}
	return strings.Join(out, " ")
}

func importHook(e *Engine, eps ...int) {
	var list []string
	for _, ep := range eps {
		list = append(list, fmt.Sprintf(`{"seasonNumber":1,"episodeNumber":%d}`, ep))
	}
	e.dvrDupesAfterImport(context.Background(), "sonarr", []byte(`{"eventType":"Download","series":{"id":5,"title":"Andor"},"episodes":[`+strings.Join(list, ",")+`]}`))
}

// The preview: E01's copy is in Plex, so its recording would go; E02's isn't
// yet, so it waits. Nothing is deleted by looking.
func TestDVRDupesPreview(t *testing.T) {
	e, px := dupeSetup(t, nil)
	got, problems := e.DVRDupesPreview(context.Background())
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if s := states(got); s != "r1:ready r2:waiting" {
		t.Fatalf("preview: %s", s)
	}
	if got[0].CopyKey != "k1" || got[0].Item != "S01E01" {
		t.Fatalf("E01: %+v", got[0])
	}
	if len(px.gone()) != 0 {
		t.Fatal("the preview deleted something")
	}
}

// A match is deleted, with a line in the history; a recording Sonarr's copy
// hasn't reached Plex for waits and goes once it arrives.
func TestDVRDupeRemovedAfterImport(t *testing.T) {
	e, px := dupeSetup(t, nil)
	ctx := context.Background()
	// Off by default: an import does nothing.
	importHook(e, 1, 2)
	e.checkDVRDupes(ctx)
	if len(px.gone()) != 0 || len(e.waitingImports(ctx)) != 0 {
		t.Fatal("the switch is off by default")
	}
	e.SetDVRDupes(ctx, true)
	importHook(e, 1, 2)
	e.checkDVRDupes(ctx)
	if g := px.gone(); len(g) != 1 || g[0] != "r1" {
		t.Fatalf("deleted %v, want only r1", g)
	}
	if w := e.waitingImports(ctx); len(w) != 1 || w[0].Episode != 2 {
		t.Fatalf("E02 should still be waiting: %+v", w)
	}
	var n int
	e.st.DB.QueryRow(`SELECT COUNT(*) FROM autodelete_log WHERE title='Andor (2022)' AND item='S01E01' AND status LIKE 'deleted%'`).Scan(&n)
	if n != 1 {
		t.Fatal("the delete isn't in Auto-Delete History")
	}
	// Still not in Plex: still waiting, nothing deleted.
	e.checkDVRDupes(ctx)
	if len(px.gone()) != 1 || len(e.waitingImports(ctx)) != 1 {
		t.Fatal("E02 went before Sonarr's copy was in Plex")
	}
	// Sonarr's E02 arrives in Plex.
	px.mu.Lock()
	px.items["k2"] = episodeJSON("k2", "Andor", "TV", 1, 2, "2022-09-21", "/data/tv/Andor/Season 1/Andor - S01E02.mkv")
	px.mu.Unlock()
	e.checkDVRDupes(ctx)
	if g := px.gone(); len(g) != 2 || g[1] != "r2" {
		t.Fatalf("deleted %v, want r2 too", g)
	}
	if len(e.waitingImports(ctx)) != 0 {
		t.Fatal("nothing should be waiting now")
	}
}

// An import of an episode with no recording leaves every recording alone.
func TestDVRDupeNoMatchLeftAlone(t *testing.T) {
	e, px := dupeSetup(t, nil)
	ctx := context.Background()
	e.SetDVRDupes(ctx, true)
	importHook(e, 3)
	e.checkDVRDupes(ctx)
	if len(px.gone()) != 0 {
		t.Fatalf("deleted %v", px.gone())
	}
	if len(e.waitingImports(ctx)) != 0 {
		t.Fatal("an episode with no recording shouldn't wait")
	}
	// A recording of another show isn't touched either, even with the
	// same season and episode.
	px.mu.Lock()
	px.items["r1"] = episodeJSON("r1", "Ghosts", "DVR", 1, 1, "2021-10-07", "/dvr/Ghosts/Season 1/Ghosts - S01E01.ts")
	px.mu.Unlock()
	e.st.DB.Exec(`UPDATE plex_items SET grandparent_title='Ghosts', file='/dvr/Ghosts/Season 1/Ghosts - S01E01.ts' WHERE rating_key='r1'`)
	importHook(e, 1)
	e.checkDVRDupes(ctx)
	if len(px.gone()) != 0 {
		t.Fatalf("deleted another show's recording: %v", px.gone())
	}
}

// A recording whose episode is on screen is held, and goes after.
func TestDVRDupeHeldWhilePlaying(t *testing.T) {
	e, px := dupeSetup(t, nil)
	ctx := context.Background()
	e.SetDVRDupes(ctx, true)
	nowPlaying(t, e.st, model.Media{Kind: model.Episode, Title: "Ep 1", ShowTitle: "Andor (2022)", Season: 1, Episode: 1})
	importHook(e, 1)
	e.checkDVRDupes(ctx)
	if len(px.gone()) != 0 {
		t.Fatal("deleted while playing")
	}
	if got, _ := e.DVRDupesPreview(ctx); !strings.Contains(states(got), "r1:playing") {
		t.Fatalf("preview: %s", states(got))
	}
	if len(e.waitingImports(ctx)) != 1 {
		t.Fatal("a held recording should be tried again")
	}
	e.st.DB.Exec(`DELETE FROM sessions`)
	e.checkDVRDupes(ctx)
	if g := px.gone(); len(g) != 1 || g[0] != "r1" {
		t.Fatalf("after playback: deleted %v", g)
	}
}

// Matching by air date when the recording's season and episode are wrong;
// and a recording Plex keeps together with another file is never deleted.
func TestDVRDupeByAirDateAndShared(t *testing.T) {
	arrEps := `[{"id":1,"seasonNumber":1,"episodeNumber":1,"airDate":"2022-09-21","episodeFileId":10,"hasFile":true},
		{"id":2,"seasonNumber":1,"episodeNumber":2,"airDate":"2022-09-28","episodeFileId":20,"hasFile":true}]`
	arr := &fakeArrEps{fakeArr: fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/Season 1/Andor - S01E01.mkv"},{"id":20,"path":"/tv/Andor/Season 1/Andor - S01E02.mkv"}]`}, eps: arrEps}
	e, px := dupeSetup(t, arr)
	ctx := context.Background()
	// The DVR guessed S00E00, but aired the day Sonarr's E01 did. Sonarr's E02
	// aired another day here, so the date is unique.
	px.mu.Lock()
	px.items["r1"] = episodeJSON("r1", "Andor (2022)", "DVR", 0, 0, "2022-09-21", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E01.ts")
	px.items["r2"] = episodeJSON("r2", "Andor (2022)", "DVR", 1, 2, "2022-09-28", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E02.ts", "/tv/other/Andor - S01E02.mkv")
	px.mu.Unlock()
	got, problems := e.DVRDupesPreview(ctx)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	if s := states(got); s != "r1:ready r2:shared" || !got[0].ByDate {
		t.Fatalf("preview: %s %+v", s, got)
	}
	if err := e.CleanDVRDupes(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if g := px.gone(); len(g) != 1 || g[0] != "r1" {
		t.Fatalf("clean up deleted %v, want only r1", g)
	}
}

// fakeArrEps is fakeArr with its own episode list.
type fakeArrEps struct {
	fakeArr
	eps string
}

func (f *fakeArrEps) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/api/v3/episode" {
		io.WriteString(w, f.eps)
		return
	}
	f.fakeArr.ServeHTTP(w, r)
}

// Waiting imports are given up on after two days.
func TestDVRDupeGivesUp(t *testing.T) {
	e, px := dupeSetup(t, nil)
	ctx := context.Background()
	e.SetDVRDupes(ctx, true)
	e.setWaitingImports(ctx, []waitingImport{{"sonarr", 5, 1, 2, time.Now().Add(-dvrDupesGiveUp - time.Hour).Unix()}})
	e.checkDVRDupes(ctx)
	if len(px.gone()) != 0 || len(e.waitingImports(ctx)) != 0 {
		t.Fatalf("gone %v, waiting %+v", px.gone(), e.waitingImports(ctx))
	}
}
