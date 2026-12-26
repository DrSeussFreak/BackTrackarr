package store

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func searchWords(t *testing.T, st *Store, q string, limit int, hidden ...string) []string {
	t.Helper()
	hits, err := st.Search(context.Background(), q, limit, hidden...)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, h := range hits {
		w := h.Kind + " " + h.Title
		if h.InPlex {
			w += " (Plex)"
		}
		out = append(out, w)
	}
	return out
}

// Search finds what is in Plex when nobody played it yet, once, and nothing
// that is hidden or gone from Plex.
func TestSearchFindsUnplayedPlexTitles(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	stone := model.Media{Kind: model.Movie, Title: "Harry Potter and the Stone", Year: 2001}
	renamed := model.Media{Kind: model.Movie, Title: "Harry Potter 2", Year: 2002, PlexGUID: "plex://movie/2"}
	known := model.Media{Kind: model.Episode, ShowTitle: "Potter's Barn", Season: 1, Episode: 1, Title: "Potter Begins"}
	for _, m := range []*model.Media{&stone, &renamed, &known} {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`INSERT INTO plex_items (server_id, rating_key, section_id, type, guid, title, year, grandparent_title, parent_title, parent_idx, idx, seen_at, deleted_at) VALUES
		('s','1','1','movie','plex://movie/1','Harry Potter and the Stone',2001,NULL,NULL,NULL,NULL,1,NULL),
		('s','2','1','movie','plex://movie/2','Harry Potter and the Chamber',2002,NULL,NULL,NULL,NULL,1,NULL),
		('s','3','1','movie','plex://movie/3','Harry Potter and the Goblet',2005,NULL,NULL,NULL,NULL,1,NULL),
		('s','3b','4','movie','plex://movie/3','Harry Potter and the Goblet',2005,NULL,NULL,NULL,NULL,1,NULL),
		('s','4','1','movie','plex://movie/4','Harry Potter Gone',2006,NULL,NULL,NULL,NULL,1,99),
		('s','5','2','show','plex://show/5','Harry Potter',2026,NULL,NULL,NULL,NULL,1,NULL),
		('s','6','2','show','plex://show/6','Potter''s Barn',2010,NULL,NULL,NULL,NULL,1,NULL),
		('s','7','2','episode','plex://episode/7','Potter Begins',2010,'Potter''s Barn','Season 1',1,1,1,NULL),
		('s','8','2','episode','plex://episode/8','Potter Returns',2010,'Potter''s Barn','Season 1',1,2,1,NULL),
		('s','9','3','album','plex://album/9','Potter Songs',2011,NULL,'The Kiln',NULL,NULL,1,NULL),
		('s','10','3','album','plex://album/10','Potter Read Aloud',2012,NULL,'A Reader',NULL,NULL,1,NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO shelf_items (media_type, source, ext_key, title, norm_key, first_seen, updated_at) VALUES ('audiobook','t','a','Potter Read Aloud','potter read aloud',1,1)`); err != nil {
		t.Fatal(err)
	}
	want := []string{"movie Harry Potter and the Stone", "movie Harry Potter 2", "movie Harry Potter and the Goblet (Plex)",
		"show Potter's Barn", "show Harry Potter (Plex)", "episode Potter Begins", "episode Potter Returns (Plex)",
		"album Potter Songs (Plex)", "audiobook Potter Read Aloud"}
	got := searchWords(t, st, "potter", 8)
	count := map[string]int{}
	for _, g := range got {
		count[g]++
	}
	for _, w := range want {
		if count[w] != 1 {
			t.Errorf("%q is there %d times", w, count[w])
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %q", got)
	}
	// The exact name leads its group, played or not.
	if got := searchWords(t, st, "harry potter", 1); fmt.Sprint(got) != "[movie Harry Potter and the Stone show Harry Potter (Plex)]" &&
		fmt.Sprint(got) != "[movie Harry Potter 2 show Harry Potter (Plex)]" {
		t.Errorf("one of each: %q", got)
	}
	hits, _ := st.Search(ctx, "potter returns", 8)
	if len(hits) != 1 || hits[0].Season != 1 || hits[0].Episode != 2 || hits[0].Show != "Potter's Barn" || hits[0].ID != 0 {
		t.Errorf("%+v", hits)
	}
	// Hidden libraries: only what another library has as well.
	for _, g := range searchWords(t, st, "potter", 8, "2", "3", "1") {
		if g == "show Harry Potter (Plex)" || g == "album Potter Songs (Plex)" || g == "episode Potter Returns (Plex)" {
			t.Errorf("hidden: %q", g)
		}
	}
	if got := searchWords(t, st, "goblet", 8, "1"); len(got) != 1 {
		t.Errorf("also in a library that isn't hidden: %q", got)
	}
	if got := searchWords(t, st, "goblet", 8, "1", "4"); len(got) != 0 {
		t.Errorf("only in hidden libraries: %q", got)
	}
}

// Every key pressed searches, so a large library must answer quickly. It does
// as long as the index alone is read, never the items' whole Plex records.
// That is what is checked: a time limit fails on a slow computer.
func TestSearchPlexReadsOnlyTheIndex(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rows, err := st.DB.Query("EXPLAIN QUERY PLAN "+plexSearchSQL, "movie", "%the%", "the", hiddenJSON([]string{"1"}))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var id, parent, unused int
		var step string
		if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(step, "plex_items") {
			found = true
			if !strings.Contains(step, "USING COVERING INDEX plex_items_report") {
				t.Errorf("reads whole records: %s", step)
			}
		}
	}
	if err := rows.Err(); err != nil || !found {
		t.Errorf("no plan for plex_items: %v", err)
	}
}

// The same for the films, shows and episodes in the watch history.
func TestSearchHistoryReadsOnlyIndexes(t *testing.T) {
	st := openTest(t)
	for name, q := range map[string][2]string{
		"films":    {movieSearchSQL, "COVERING INDEX media_title"},
		"shows":    {showSearchSQL, "COVERING INDEX media_episodes"},
		"episodes": {episodeSearchSQL, "COVERING INDEX media_episodes"},
		"shelf":    {shelfSearchSQL, "shelf_items"},
	} {
		rows, err := st.DB.Query("EXPLAIN QUERY PLAN "+q[0], "%the%", "the", 8)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for rows.Next() {
			var id, parent, unused int
			var step string
			if err := rows.Scan(&id, &parent, &unused, &step); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(step, " m ") || strings.Contains(step, "shelf_items") {
				found = true
				if !strings.Contains(step, q[1]) || strings.HasPrefix(step, "SCAN") && !strings.Contains(step, "COVERING INDEX") {
					t.Errorf("%s: opens every record: %s", name, step)
				}
			}
		}
		if err := rows.Err(); err != nil || !found {
			t.Errorf("%s: no plan: %v", name, err)
		}
		rows.Close()
	}
}
