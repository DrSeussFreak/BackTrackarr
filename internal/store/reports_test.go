package store

import (
	"context"
	"testing"
	"time"
)

func reportSeed(t *testing.T, st *Store) {
	t.Helper()
	film := pack([]byte(`{"Media":[{"videoResolution":"4k","Part":[{"size":4000}]},{"videoResolution":"1080","Part":[{"size":1000}]}]}`))
	kid := pack([]byte(`{"Media":[{"videoResolution":"720","Part":[{"size":700}]}]}`))
	ep := pack([]byte(`{"Media":[{"videoResolution":"sd","Part":[{"size":50},{"size":50}]}]}`))
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO plex_items (server_id, rating_key, section_id, section_title, type, guid, title, year, seen_at, added_at, data) VALUES
			('srv','1','1','Films','movie','plex://movie/a','Alpha',2020,1,1000,?),
			('srv','2','2','Kids','movie','plex://movie/k','Kid Film',2021,1,2000,?),
			('srv','5','1','Films','movie','plex://movie/u','Unseen',2019,1,500,NULL),
			('srv','6','3','TV','show','plex://show/s','Some Show',2018,1,400,NULL),
			('srv','7','3','TV','show','plex://show/n','Never Show',2017,1,300,NULL),
			('srv','8','3','TV','episode','plex://episode/s1','Pilot',2018,1,2500,?)`, []any{film, kid, ep}},
		{`UPDATE plex_items SET grandparent_title='Some Show' WHERE rating_key='8'`, nil},
		{`INSERT INTO media (id, kind, title, year, plex_guid, duration_s, updated_at) VALUES
			(1,'movie','Alpha',2020,'plex://movie/a',7200,1),(2,'movie','Kid Film',2021,'plex://movie/k',3600,1)`, nil},
		{`INSERT INTO media (id, kind, title, show_title, season, episode, plex_guid, duration_s, updated_at) VALUES
			(3,'episode','Pilot','Some Show',1,1,'plex://episode/s1',1800,1)`, nil},
		{`INSERT INTO plays (media_id, user, watched_at, source, player, product) VALUES
			(1,'ann',2000,'t','TV','Plex for TV'),(1,'ann',2100,'t','TV','Plex for TV'),(1,'bob',2200,'t','Phone','Frontarr'),
			(2,'bob',2300,'t','Phone','Frontarr'),(3,'ann',2400,'t',NULL,NULL),(1,'ann',9000,'t','TV','')`, nil},
	} {
		if _, err := st.DB.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("%v\n%s", err, q.sql)
		}
	}
}

func rowOf(l []ReportRow, name string) ReportRow {
	for _, r := range l {
		if r.Name == name {
			return r
		}
	}
	return ReportRow{}
}

func TestReport(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	reportSeed(t, st)
	for _, m := range []string{StreamDirect, StreamConverted, StreamRepack} { // once converted, it stays converted
		if err := st.NoteStream(ctx, Stream{Key: "s1|1", User: "ann", Kind: "movie", Title: "Alpha", Section: "1", Mode: m}); err != nil {
			t.Fatal(err)
		}
	}
	st.NoteStream(ctx, Stream{Key: "s2|2", User: "bob", Kind: "movie", Title: "Kid Film", Section: "2", Mode: StreamDirect})
	now := time.Now().Unix()

	// Everyone, everything shown, plays 1000..5000.
	r, err := st.Report(ctx, ReportQuery{From: 1000, To: 5000, Loc: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	if r.Plays != 5 || r.Hours != 7.5 || r.Titles != 3 {
		t.Fatalf("plays %d hours %v titles %d, want 5, 7.5, 3", r.Plays, r.Hours, r.Titles)
	}
	if a, b := rowOf(r.People, "ann"), rowOf(r.People, "bob"); a.Plays != 3 || a.Hours != 4.5 || b.Plays != 2 || b.Hours != 3 {
		t.Errorf("people: %+v", r.People)
	}
	if f, k, tv := rowOf(r.Libraries, "Films"), rowOf(r.Libraries, "Kids"), rowOf(r.Libraries, "TV"); f.Plays != 3 || f.Section != "1" || k.Plays != 1 || tv.Plays != 1 {
		t.Errorf("libraries: %+v", r.Libraries)
	}
	if rowOf(r.Devices, "TV").Plays != 2 || rowOf(r.Devices, "Phone").Plays != 2 || rowOf(r.Devices, "Unknown").Plays != 1 || rowOf(r.Apps, "Frontarr").Plays != 2 {
		t.Errorf("devices: %+v apps: %+v", r.Devices, r.Apps)
	}
	if r.Top[0].Title != "Alpha" || r.Top[0].Plays != 3 || r.Top[0].People != 2 || len(r.Days) != 1 || r.Days[0].Day != "1970-01-01" || r.Hours24[0] != 5 {
		t.Errorf("top %+v days %+v hours %v", r.Top, r.Days, r.Hours24)
	}
	if r.Never.Movies != 1 || r.Never.Shows != 1 || len(r.Never.Items) != 2 || r.Never.Items[0].Title != "Never Show" || r.Never.Items[1].Title != "Unseen" {
		t.Errorf("never: %+v", r.Never)
	}
	if r.Added.Movies != 2 || r.Added.Episodes != 1 || len(r.Added.Recent) != 3 || r.Added.Recent[0].Title != "Some Show" || r.Added.Recent[0].Kind != "show" {
		t.Errorf("added: %+v", r.Added)
	}

	// Streams are dated when seen: now.
	r, _ = st.Report(ctx, ReportQuery{From: now - 60, To: now + 60})
	if rowOf(r.Streams, StreamConverted).Plays != 1 || rowOf(r.Streams, StreamDirect).Plays != 1 || len(r.StreamsBy) != 2 {
		t.Errorf("streams: %+v %+v", r.Streams, r.StreamsBy)
	}

	// One person, with the Kids library hidden.
	r, _ = st.Report(ctx, ReportQuery{User: "bob", From: 1000, To: 5000, Hidden: []string{"2"}})
	if r.Plays != 1 || len(r.People) != 1 || rowOf(r.Libraries, "Kids").Plays != 0 || r.Added.Movies != 1 {
		t.Errorf("bob without Kids: plays %d people %+v libraries %+v added %+v", r.Plays, r.People, r.Libraries, r.Added)
	}
	if r.Never.Movies != 1 || r.Never.Shows != 2 { // bob never played a show; Kid Film is hidden, not "never watched"
		t.Errorf("bob never: %+v", r.Never)
	}
	r, _ = st.Report(ctx, ReportQuery{User: "bob", From: now - 60, To: now + 60, Hidden: []string{"2"}})
	if len(r.Streams) != 0 {
		t.Errorf("bob's stream was in a hidden library: %+v", r.Streams)
	}

	// Everyone, but only the people shown.
	r, _ = st.Report(ctx, ReportQuery{From: 1000, To: 5000, Visible: []string{"Ann"}})
	if r.Plays != 3 || len(r.People) != 1 {
		t.Errorf("only ann shown: %d %+v", r.Plays, r.People)
	}

	// Storage: by library and by quality, less what is hidden.
	sg, err := st.StorageWait(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sg.Bytes != 5800 || sg.Files != 5 || sg.Libraries[0].Name != "Films" || sg.Libraries[0].Bytes != 5000 || sg.Qualities[0].Name != "4K" || sg.Qualities[0].Bytes != 4000 {
		t.Errorf("storage: %+v", sg)
	}
	sg, _ = st.StorageWait(ctx, []string{"2"})
	if sg.Bytes != 5100 || len(sg.Libraries) != 2 {
		t.Errorf("storage without Kids: %+v", sg)
	}
}

// Never-watched is remembered between reports, and a new play is seen at once.
func TestReportNeverSeesNewPlay(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	reportSeed(t, st)
	if _, err := st.DB.Exec(`INSERT INTO media (id, kind, title, year, plex_guid, duration_s, updated_at) VALUES (9,'movie','Unseen',2019,'plex://movie/u',6000,1)`); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"", "ann"} {
		q := ReportQuery{From: 0, To: 5000, User: user}
		before, err := st.Report(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordPlay(ctx, 9, "ann", time.Unix(3000+int64(len(user)), 0), "t", "TV", false); err != nil {
			t.Fatal(err)
		}
		after, err := st.Report(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		want := before.Never.Movies
		if user == "" {
			want-- // the first play of Unseen; ann's second changes nothing for her
		}
		if user == "" && after.Never.Movies != want {
			t.Errorf("user %q: %d films never watched after the play, want %d", user, after.Never.Movies, want)
		}
		if user == "ann" && after.Never.Movies != before.Never.Movies {
			t.Errorf("ann: never watched changed from %d to %d on a second play", before.Never.Movies, after.Never.Movies)
		}
	}
	// bob has not seen it; ann has.
	bob, _ := st.Report(ctx, ReportQuery{From: 0, To: 5000, User: "bob"})
	ann, _ := st.Report(ctx, ReportQuery{From: 0, To: 5000, User: "ann"})
	has := func(r *Report) bool {
		for _, it := range r.Never.Items {
			if it.Title == "Unseen" {
				return true
			}
		}
		return false
	}
	if !has(bob) || has(ann) {
		t.Errorf("Unseen never watched: bob %v (want true), ann %v (want false)", has(bob), has(ann))
	}
}
