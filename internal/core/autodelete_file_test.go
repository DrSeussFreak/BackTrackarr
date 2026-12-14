package core

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A watch can be filed here under another episode number than Sonarr's (two
// sources numbering a season differently). The file then has no watch on
// record under its own number, so Plex is asked about the file itself: when
// Plex shows that exact file as watched by everyone, it goes. Nothing short
// of that counts.
func TestAutoDeleteConfirmsByTheFileInPlex(t *testing.T) {
	ctx := context.Background()
	// Sonarr: S01E02 is file 20, at its own path.
	arr := &fakeArr{tags: "[]", files: `[{"id":10,"path":"/tv/Andor/Andor.S01E01.mkv"},{"id":20,"path":"/tv/Andor/Andor.S01E02.mkv"},{"id":30,"path":"/tv/Andor/Andor.S01E03E04.mkv"}]`}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	f := newFakePlex("srvA")
	// Plex has the same file (another mount), not watched yet.
	f.add(map[string]any{"ratingKey": "42", "type": "episode", "title": "Two", "index": 2, "parentIndex": 1, "guid": "plex://episode/andor2",
		"grandparentTitle": "Andor", "viewCount": 0, "librarySectionTitle": "TV",
		"Media": []any{map[string]any{"Part": []any{map[string]any{"file": "/media/TV Shows/Andor/Andor.S01E02.mkv"}}}}})
	cfg := &config.Config{Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: srv.URL, APIKey: "k"}}}
	e, st, _ := testEngine(t, f, cfg)
	e.SetAutoDeleteOptions(ctx, DeleteOptions{DelayHours: 0})
	st.SaveArrItem(ctx, store.ArrItem{Instance: "sonarr", ArrID: 5, Kind: "series", Title: "Andor", TVDB: 393189, Data: []byte(`{}`)})
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,guid,data,seen_at) VALUES('srvA','42','TV','episode','Two','plex://episode/andor2',?,1)`, packForTest(t, `{}`))
	// The play is on record, but under episode 9: the row that carries this
	// Plex item is numbered differently here than in Sonarr.
	m := model.Media{Kind: model.Episode, Title: "Two", ShowTitle: "Andor", Season: 1, Episode: 9, ShowIDs: model.IDs{TVDB: 393189}, PlexGUID: "plex://episode/andor2"}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	st.RecordPlay(ctx, m.ID, "alice", time.Now().Add(-72*time.Hour), "plex-webhook", "", false)
	st.SaveDeleteRule(ctx, "sonarr", 5, []string{"alice"}, true, 0)

	preview := func() *DeletePreview {
		t.Helper()
		p, err := e.PreviewDeletes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Plex doesn't show the file as watched: nothing.
	if p := preview(); len(p.Ready)+len(p.Waiting) != 0 {
		t.Fatalf("not watched in Plex: %+v", p)
	}
	// Plex shows it watched: that file, and only that file, is ready.
	f.mu.Lock()
	f.items["42"]["viewCount"] = 1
	f.items["42"]["lastViewedAt"] = time.Now().Add(-2 * time.Hour).Unix()
	f.mu.Unlock()
	p := preview()
	if len(p.Ready) != 1 || p.Ready[0].Item != "S01E02" || p.Ready[0].FileID != 20 || !strings.Contains(p.Ready[0].Note, "exact file") {
		t.Fatalf("the file Plex shows as watched: %+v", p)
	}
	// Someone else must watch too, and Plex doesn't know them: nothing.
	st.SaveDeleteRule(ctx, "sonarr", 5, []string{"alice", "carol"}, true, 0)
	if p := preview(); len(p.Ready)+len(p.Waiting) != 0 {
		t.Fatalf("carol can't be confirmed: %+v", p)
	}
	// A different file of the same name elsewhere doesn't count for file 10.
	st.SaveDeleteRule(ctx, "sonarr", 5, []string{"alice"}, true, 0)
	if p := preview(); len(p.Ready) != 1 {
		t.Fatalf("only the one file: %+v", p)
	}
	if len(arr.writes()) != 0 || len(f.writes) != 0 {
		t.Fatal("a preview changed something")
	}
	// And it is really deleted, through Sonarr.
	e.SetAutoDelete(ctx, true)
	if err := e.RunAutoDeleteOnce(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if got := arr.writes(); len(got) != 2 || got[1] != "DELETE /api/v3/episodefile/20" {
		t.Fatalf("deleted: %v", got)
	}
}

func TestFileName(t *testing.T) {
	for in, want := range map[string]string{"/tv/A/Show.S01E02.mkv": "show.s01e02.mkv", `D:\TV\A\Show.S01E02.mkv`: "show.s01e02.mkv", "x.mkv": "x.mkv"} {
		if got := fileName(in); got != want {
			t.Errorf("%s: %q", in, got)
		}
	}
}
