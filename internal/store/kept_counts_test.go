package store

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

// The library's counts are kept between pages, so whatever changes them has
// to say so.
func TestKeptCountsFollowEveryChange(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	future := time.Now().Unix() + 100
	item := func(key, sec, data string) error {
		_, err := st.SaveItem(ctx, &PlexItem{ServerID: "s", RatingKey: key, SectionID: sec, SectionTitle: "Lib " + sec, Type: "movie", Title: "T" + key, Data: []byte(data)})
		return err
	}
	list := func(kind, key string) error {
		_, err := st.SaveList(ctx, &PlexList{ServerID: "s", Kind: kind, Owner: "ann", RatingKey: key, SectionID: "1", Title: "L" + key, Data: []byte(`{"title":"L"}`)})
		return err
	}
	arr := func(id int64) error {
		_, err := st.SaveArrItem(ctx, ArrItem{Instance: "radarr", ArrID: id, Kind: "movie", Title: "A", Data: []byte(`{}`)})
		return err
	}
	var before *ArchiveSummary
	for _, step := range []struct {
		name string
		do   func() error
	}{
		{"new title", func() error { return item("1", "1", `{"title":"a"}`) }},
		{"another library", func() error { return item("2", "2", `{"title":"b"}`) }},
		{"a changed title keeps a copy", func() error { return item("1", "1", `{"title":"c"}`) }},
		{"a third title", func() error { return item("3", "2", `{"title":"d"}`) }},
		{"one title gone", func() error { return st.MarkPlexItemGone(ctx, "3") }},
		{"a title and what is under it gone", func() error { return st.MarkPlexTreeGone(ctx, "s", "2") }},
		{"a library's titles gone", func() error { _, err := st.MarkItemsDeleted(ctx, "s", "1", future); return err }},
		{"new playlist", func() error { return list("playlist", "10") }},
		{"new collection", func() error { return list("collection", "11") }},
		{"playlists gone", func() error { _, err := st.MarkListsDeleted(ctx, "s", "playlist", "ann", future); return err }},
		{"collections gone", func() error { _, err := st.MarkCollectionsDeleted(ctx, "s", "1", future); return err }},
		{"new Radarr title", func() error { return arr(1) }},
		{"second Radarr title", func() error { return arr(2) }},
		{"one Radarr title gone", func() error { return st.MarkArrItemDeleted(ctx, "radarr", 1) }},
		{"all Radarr titles gone", func() error { _, err := st.MarkArrDeleted(ctx, "radarr", future); return err }},
		{"a duplicate copy removed", func() error {
			if _, err := st.DB.Exec(`INSERT INTO plex_versions(kind,ref_id,captured_at,hash,data) SELECT kind,ref_id,captured_at+1,'x',data FROM plex_versions LIMIT 1`); err != nil {
				return err
			}
			st.archGen.Add(1)
			if before, err = st.ArchiveSummary(ctx); err != nil { // with the duplicate
				return err
			}
			r, err := st.TidyVersions(ctx, func(TidyResult) {})
			if err == nil && r.Removed == 0 {
				return fmt.Errorf("nothing removed")
			}
			return err
		}},
	} {
		if before, err = st.ArchiveSummary(ctx); err != nil {
			t.Fatal(err)
		}
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got, err := st.ArchiveSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		want, err := st.archiveSummary(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the page shows %+v, really %+v", step.name, got, want)
		}
		if reflect.DeepEqual(got, before) {
			t.Errorf("%s: changed nothing, so this step checks nothing", step.name)
		}
	}
}

// What changes nothing that is counted leaves the kept counts alone: the
// nightly archive and the cleanup go through every title.
func TestKeptCountsStayWhenNothingChanged(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	future := time.Now().Unix() + 100
	save := func(title, data string) {
		t.Helper()
		if _, err := st.SaveItem(ctx, &PlexItem{ServerID: "s", RatingKey: "1", SectionID: "1", SectionTitle: "L", Type: "movie", Title: title, Data: []byte(data)}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SaveList(ctx, &PlexList{ServerID: "s", Kind: "playlist", Owner: "ann", RatingKey: "2", Title: "P", Data: []byte(`{}`)}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SaveArrItem(ctx, ArrItem{Instance: "r", ArrID: 1, Kind: "movie", Title: "A", Data: []byte(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	save("T", `{"title":"T"}`)
	save("U", `{"title":"U"}`) // keeps a copy
	gen := st.archGen.Load()
	save("U", `{"title":"U"}`)
	save("U", `{"title":"U","viewCount":3}`) // Plex only touched it
	if _, err := st.TidyVersions(ctx, func(TidyResult) {}); err != nil {
		t.Fatal(err)
	}
	_, e1 := st.MarkItemsDeleted(ctx, "s", "1", 1)
	_, e2 := st.MarkListsDeleted(ctx, "s", "playlist", "ann", 1)
	_, e3 := st.MarkArrDeleted(ctx, "r", 1)
	_, e4 := st.MarkCollectionsDeleted(ctx, "s", "1", future)
	for _, err := range []error{e1, e2, e3, e4, st.MarkPlexItemGone(ctx, "99"), st.MarkPlexTreeGone(ctx, "s", "99"), st.MarkArrItemDeleted(ctx, "r", 99)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := st.archGen.Load(); n != gen {
		t.Errorf("counted again %d times for nothing", n-gen)
	}
	// What was gone and comes back is counted again, though nothing else is new.
	for _, gone := range []func() error{
		func() error { return st.MarkPlexItemGone(ctx, "1") },
		func() error { _, err := st.MarkListsDeleted(ctx, "s", "playlist", "ann", future); return err },
		func() error { return st.MarkArrItemDeleted(ctx, "r", 1) },
	} {
		if err := gone(); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ArchiveSummary(ctx); err != nil {
			t.Fatal(err)
		}
		save("U", `{"title":"U","viewCount":3}`)
		got, _ := st.ArchiveSummary(ctx)
		want, err := st.archiveSummary(ctx)
		if err != nil || !reflect.DeepEqual(got, want) || got.Playlists != 1 || got.ArrItems["r"] != 1 || got.Sections[0].Counts["movie"] != 1 {
			t.Errorf("back again: %+v, really %+v, %v", got, want, err)
		}
	}
}

func TestSummaryStands(t *testing.T) {
	for _, c := range []struct {
		same      bool
		age, cost time.Duration
		want      bool
	}{
		{true, time.Minute, 0, true}, {true, 6 * time.Minute, time.Second, false},
		{false, 0, time.Millisecond, false}, {false, 5 * time.Second, time.Second, true}, {false, 11 * time.Second, time.Second, false},
	} {
		now := int64(1)
		if !c.same {
			now = 2
		}
		if got := summaryStands(1, now, c.age, c.cost); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}

// Someone with a hidden library doesn't hide it from everybody else.
func TestKeptCountsAreNotShared(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	for i, sec := range []string{"1", "2"} {
		if _, err := st.SaveItem(ctx, &PlexItem{ServerID: "s", RatingKey: fmt.Sprint(i), SectionID: sec, SectionTitle: sec, Type: "movie", Title: "T", Data: []byte(`{}`)}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := st.ArchiveSummary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a.Sections = slices.DeleteFunc(a.Sections, func(x *ArchiveSection) bool { return x.SectionID == "1" })
	b, err := st.ArchiveSummary(ctx)
	if err != nil || len(a.Sections) != 1 || len(b.Sections) != 2 || b.Sections[0] == nil || b.Sections[1] == nil {
		t.Errorf("%d and %d libraries, %v", len(a.Sections), len(b.Sections), err)
	}
}

func TestShelfStatuses(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for i, x := range [][2]any{{"book", "read"}, {"book", "read"}, {"book", "Reading"}, {"book", nil}, {"book", ""}, {"book", " "},
		{"audiobook", "read"}, {"audiobook", "abandoned"}, {"game", "played"}} {
		if _, err := st.DB.Exec(`INSERT INTO shelf_items(media_type,source,ext_key,title,norm_key,status,first_seen,updated_at) VALUES(?,'x',?,'T','t',?,1,1)`, x[0], i, x[1]); err != nil {
			t.Fatal(err)
		}
	}
	for kind, want := range map[string][]string{"": {"Reading", "abandoned", "read"}, "book": {"Reading", "read"}, "audiobook": {"abandoned", "read"}, "game": {"played"}} {
		if got, err := st.ShelfStatuses(context.Background(), kind); err != nil || !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q, %v", kind, got, want, err)
		}
	}
}
