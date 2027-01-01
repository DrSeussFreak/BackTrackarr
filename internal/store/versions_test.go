package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const plexEpisode = `{"ratingKey":"12","title":"%s","summary":"%s","updatedAt":%d,"audienceRating":%g,"userRating":%g,
"thumb":"/library/metadata/12/thumb/%[3]d","Image":[{"type":"snapshot","url":"/library/metadata/12/thumb/%[3]d"}],
"Media":[{"id":9,"Part":[{"file":"%[6]s","Stream":[{"id":1,"selected":%[7]v},{"id":2}]}]}]}`

func episode(title, summary string, at int, score, mine float64, file string, picked bool) []byte {
	return []byte(fmt.Sprintf(plexEpisode, title, summary, at, score, mine, file, picked))
}

func versions(t *testing.T, st *Store) int64 {
	t.Helper()
	n, err := st.VersionCount(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Plex touching a title isn't a change to it; an edit, your own rating or a
// new file is.
func TestOnlyRealChangesKeepAVersion(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	save := func(data []byte) {
		t.Helper()
		if _, err := st.SaveItem(context.Background(), &PlexItem{ServerID: "s", RatingKey: "12", Type: "episode", Data: data}); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range []struct {
		what string
		data []byte
		kept int64
	}{
		{"new", episode("Pilot", "It starts.", 100, 7.1, 0, "/a.mkv", false), 0},
		{"touched", episode("Pilot", "It starts.", 200, 7.3, 0, "/a.mkv", true), 0},
		{"rated by you", episode("Pilot", "It starts.", 300, 7.3, 8, "/a.mkv", true), 1},
		{"touched", episode("Pilot", "It starts.", 400, 7.2, 8, "/a.mkv", false), 1},
		{"edited", episode("Pilot", "It begins.", 400, 7.2, 8, "/a.mkv", false), 2},
		{"new file", episode("Pilot", "It begins.", 400, 7.2, 8, "/b.mkv", false), 3},
		{"renamed", episode("The Pilot", "It begins.", 400, 7.2, 8, "/b.mkv", false), 4},
	} {
		save(c.data)
		if n := versions(t, st); n != c.kept {
			t.Errorf("step %d, %s: %d versions, want %d", i, c.what, n, c.kept)
		}
	}
	// What is kept now is always the latest, touched or not.
	it, err := st.GetItemByKey(context.Background(), "s", "12")
	if err != nil || it == nil {
		t.Fatal(it, err)
	}
	vs, err := st.ItemVersions(context.Background(), "item", it.ID)
	if err != nil || len(vs) != 4 || !strings.Contains(string(vs[3].Data), `"userRating":0`) || !strings.Contains(string(vs[0].Data), `"title":"Pilot"`) {
		t.Errorf("%d versions, %v", len(vs), err)
	}
}

// Colours, vote counts, cast photos and picture captions are Plex's own; who
// is in the cast is not.
func TestPlexsOwnDetailsAreNotChanges(t *testing.T) {
	same := [2]string{
		`{"title":"A","ratingCount":10,"UltraBlurColors":{"topLeft":"111111"},"Role":[{"tag":"Ann","role":"Cook","thumb":"https://example.com/1.jpg"}],"Director":[{"tag":"Bo","thumb":"x"}],"Image":[{"alt":"A","type":"coverPoster","url":"/library/metadata/1/thumb/5"}]}`,
		`{"title":"A","ratingCount":99,"UltraBlurColors":{"topLeft":"222222"},"Role":[{"tag":"Ann","role":"Cook"}],"Director":[{"tag":"Bo","thumb":"y"}],"Image":[{"alt":"a","type":"coverPoster","url":"/library/metadata/1/thumb/6"}]}`,
	}
	if a, b := essence([]byte(same[0])), essence([]byte(same[1])); string(a) != string(b) {
		t.Errorf("taken for a change:\n%s\n%s", a, b)
	}
	for _, c := range [][2]string{
		{`"Ann"`, `"Cat"`}, {`"Cook"`, `"Thief"`}, {`"Bo"`, `"Di"`}, {`"title":"A"`, `"title":"B"`}, {"coverPoster", "background"},
	} {
		if string(essence([]byte(same[0]))) == string(essence([]byte(strings.Replace(same[0], c[0], c[1], 1)))) {
			t.Errorf("%s to %s is a change", c[0], c[1])
		}
	}
}

func TestTidyVersionsKeepsEveryDifferentOne(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	if _, err := st.SaveItem(ctx, &PlexItem{ServerID: "s", RatingKey: "12", Type: "episode", Data: episode("C", "", 900, 5, 0, "/a", false)}); err != nil {
		t.Fatal(err)
	}
	it, _ := st.GetItemByKey(ctx, "s", "12")
	put := func(kind string, ref int64, at int, data []byte) {
		t.Helper()
		if _, err := st.DB.Exec(`INSERT INTO plex_versions(kind,ref_id,captured_at,hash,data) VALUES(?,?,?,'h',?)`, kind, ref, at, data); err != nil {
			t.Fatal(err)
		}
	}
	// A, A, B, A, C, C, then C now: one of each run stays, the last run goes.
	for i, n := range []string{"A", "A", "B", "A", "C", "C"} {
		put("item", it.ID, 1+i, pack(episode(n, "", 100+i, float64(i), 0, "/a", i%2 == 0)))
	}
	put("item", 9999, 1, pack(episode("Z", "", 1, 1, 0, "/z", false))) // its title is gone
	put("item", 9999, 2, pack(episode("Z", "", 2, 2, 0, "/z", false)))
	put("item", 9998, 1, []byte("not readable"))
	put("item", 9998, 2, []byte("not readable"))

	two := []ListItem{{RatingKey: "1", Title: "One"}, {Position: 1, RatingKey: "2", Title: "Two"}}
	list := &PlexList{ServerID: "s", Kind: "playlist", Owner: "me", RatingKey: "50", Title: "Mix", Data: []byte(`{"title":"Mix","updatedAt":5,"composite":"/playlists/50/composite/5"}`), Items: two}
	if _, err := st.SaveList(ctx, list); err != nil {
		t.Fatal(err)
	}
	snap := func(at int, items []ListItem) []byte {
		b, _ := json.Marshal(map[string]any{"list": json.RawMessage(fmt.Sprintf(`{"title":"Mix","updatedAt":%d,"composite":"/playlists/50/composite/%d"}`, at, at)), "items": items})
		return pack(b)
	}
	put("playlist", list.ID, 1, snap(1, two[:1]))
	put("playlist", list.ID, 2, snap(2, two))
	put("playlist", list.ID, 3, snap(3, two))
	before := versions(t, st)

	res, err := st.TidyVersions(ctx, nil)
	if err != nil || res.Looked != before || res.Removed != 6 || res.Bytes <= 0 || versions(t, st) != before-6 {
		t.Fatalf("%+v, %v, from %d to %d", res, err, before, versions(t, st))
	}
	if len(res.Differ) != 1 || res.Differ["title"] != 3 {
		t.Errorf("the kept ones differ in %v", res.Differ)
	}
	seen := map[string]bool{}
	differing(record(pack(episode("A", "x", 1, 1, 0, "/a", true))), record(pack(episode("A", "x", 9, 2, 7, "/b", false))), "", seen)
	if len(seen) != 2 || !seen["userRating"] || !seen["Media.Part.file"] {
		t.Errorf("differing says %v", seen)
	}
	vs, _ := st.ItemVersions(ctx, "item", it.ID)
	got := ""
	for _, v := range vs {
		var m struct{ Title string }
		_ = json.Unmarshal(v.Data, &m)
		got += fmt.Sprintf("%s%d ", m.Title, v.CapturedAt)
	}
	if got != "A4 B3 A2 " {
		t.Errorf("kept %q", got)
	}
	if vs, _ = st.ItemVersions(ctx, "playlist", list.ID); len(vs) != 1 || vs[0].CapturedAt != 1 {
		t.Errorf("playlist kept %d", len(vs))
	}
	if again, err := st.TidyVersions(ctx, nil); err != nil || again.Removed != 0 {
		t.Errorf("a second time: %+v, %v", again, err)
	}

	// Saving the list again: touched keeps nothing, a new order does.
	list.Data = []byte(`{"title":"Mix","updatedAt":77,"composite":"/playlists/50/composite/77"}`)
	if _, err := st.SaveList(ctx, list); err != nil || len(versionsOf(t, st, list.ID)) != 1 {
		t.Errorf("a touched playlist kept a version: %v", err)
	}
	list.Items = []ListItem{two[1], two[0]}
	if _, err := st.SaveList(ctx, list); err != nil || len(versionsOf(t, st, list.ID)) != 2 {
		t.Errorf("a new order kept no version: %v", err)
	}
}

func versionsOf(t *testing.T, st *Store, id int64) []Version {
	t.Helper()
	vs, err := st.ItemVersions(context.Background(), "playlist", id)
	if err != nil {
		t.Fatal(err)
	}
	return vs
}
