package core

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// When Sonarr has its own copy of an episode, the .ts recording of it goes,
// watched or not; nothing else does.
func TestRecordingsReplacedBySonarr(t *testing.T) {
	arr := &fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/Season 1/Andor - S01E01.mkv"},{"id":20,"path":"/tv/Andor/Season 1/Andor - S01E02.mkv"},
		{"id":30,"path":"/dvr/Andor (2022)/Season 1/Andor (2022) - S01E03.ts"}]`}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	e.plex = plex.NewClient("http://127.0.0.1:9", "x") // only needs to be there
	ctx := context.Background()
	st.DB.Exec(`UPDATE arr_items SET path='/tv/Andor' WHERE instance='sonarr' AND arr_id=5`)
	add := func(key, file string, ep int) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,grandparent_title,parent_idx,idx,file,seen_at)
			VALUES('srv',?,'9','DVR','episode','x','Andor (2022)',1,?,?,1)`, key, ep, file); err != nil {
			t.Fatal(err)
		}
	}
	add("a1", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E01.ts", 1) // Sonarr has an .mkv: goes
	add("a3", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E03.ts", 3) // Sonarr's copy IS this file: stays
	add("a4", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E04.ts", 4) // Sonarr has nothing for it (no file id 30... E4 shares 30): see below
	add("a5", "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E05.ts", 5) // Sonarr has no file: stays
	add("a2", "/tv/Andor/Season 1/Andor - S01E02.mkv", 2)               // not a recording: never
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}})

	got, problems := e.replacedRecordings(ctx)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	keys := map[string]bool{}
	for _, c := range got {
		keys[c.PlexKey] = true
		if !c.Replaced || c.Note == "" {
			t.Errorf("%s should say why it goes", c.PlexKey)
		}
	}
	// E03 and E04 share Sonarr's file 30, which is the E03 recording itself.
	if !keys["a1"] || keys["a3"] || keys["a5"] || keys["a2"] || !keys["a4"] || len(keys) != 2 {
		t.Fatalf("replaced recordings: %v", keys)
	}
	// Turned off: nothing.
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, NoReplace: true})
	if got, _ := e.replacedRecordings(ctx); len(got) != 0 {
		t.Fatalf("turned off: %+v", got)
	}
	_ = store.Recording{}
}
