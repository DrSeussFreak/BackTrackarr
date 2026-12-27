package store

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReadEpisodesOnce(t *testing.T) {
	st, do := namesDB(t)
	add := func(n int) {
		do(`INSERT INTO plex_items(server_id,rating_key,section_id,type,title,grandparent_title,parent_idx,idx,seen_at) VALUES('s',?,'1','episode',?,'Show',1,?,1)`, n, fmt.Sprint("E", n), n)
	}
	count := func(ctx context.Context) int {
		eps, err := st.PlexEpisodes(ctx, "Show")
		if err != nil {
			t.Fatal(err)
		}
		return len(eps)
	}
	page := ReadEpisodesOnce(context.Background())
	if n := count(page); n != 0 {
		t.Fatalf("%d episodes, want none", n)
	}
	add(1) // looked up in Plex because there were none
	if n := count(page); n != 1 {
		t.Errorf("%d episodes after they were added, want 1", n)
	}
	add(2)
	if n := count(page); n != 1 {
		t.Errorf("the page read them again: %d", n)
	}
	if n := count(context.Background()); n != 2 {
		t.Errorf("another page sees %d, want 2", n)
	}
}

func TestYearIsKeptUntilSomethingChanges(t *testing.T) {
	ctx := context.Background()
	st, do := namesDB(t)
	do(`INSERT INTO media(id,kind,title,updated_at) VALUES(1,'movie','A',1)`)
	play := func(at int, user string) {
		do(`INSERT INTO plays(media_id,user,watched_at,source) VALUES(1,?,?,'plex')`, user, at)
	}
	count := func(user string, hidden ...string) int {
		p, err := st.PlaysBetween(ctx, time.Unix(100, 0), time.Unix(200, 0), user, hidden...)
		if err != nil {
			t.Fatal(err)
		}
		return len(p)
	}
	play(150, "a")
	if n := count(""); n != 1 {
		t.Fatalf("%d plays, want 1", n)
	}
	play(160, "b") // written behind the store's back, so the kept answer shows
	if n := count(""); n != 1 {
		t.Errorf("read again: %d plays", n)
	}
	if n := count("b"); n != 1 {
		t.Errorf("another person's year has %d plays, want 1", n)
	}
	if n := count("", "9"); n != 2 {
		t.Errorf("with a hidden library: %d plays, want a fresh 2", n)
	}
	count("")
	play(170, "a")
	st.changed(ctx)
	if n := count(""); n != 3 {
		t.Errorf("after a change: %d plays, want 3", n)
	}
	play(400000000, "a")
	if lo, hi := st.PlayYearRange(ctx); lo != time.Unix(150, 0).Year() || hi != 1982 {
		t.Errorf("years %d to %d", lo, hi)
	}
}

func TestRecentShelfEventsByKind(t *testing.T) {
	st, do := namesDB(t)
	for i, k := range []string{"game", "book", "audiobook", "game"} {
		do(`INSERT INTO shelf_items(id,media_type,source,ext_key,title,norm_key,first_seen,updated_at) VALUES(?,?,'x',?,?,?,1,1)`, i+1, k, i, k, k)
		do(`INSERT INTO shelf_events(item_id,user,kind,ext_id,at,source) VALUES(?,'a','session',?,?,'x')`, i+1, fmt.Sprint(i), 100+i)
	}
	for kind, want := range map[string][]int64{"game": {4, 1}, "book": {2}, "": {3, 2}, "all": {4, 3, 2, 1}} {
		rows, err := st.RecentShelfEvents(context.Background(), kind, 15)
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, r := range rows {
			got = append(got, r.ItemID)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %v, want %v", kind, got, want)
		}
	}
}

func TestShowEpisodesOpensOnlySpecials(t *testing.T) {
	ctx := context.Background()
	st, do := namesDB(t)
	do(`INSERT INTO media(id,kind,title,show_title,season,episode,tmdb,tvdb,updated_at) VALUES
		(1,'episode','Pilot','Show',1,1,11,12,1),(2,'episode','Extra','Show',0,1,21,22,1),(3,'episode','Other','Else',1,1,31,32,1)`)
	do(`INSERT INTO plays(media_id,user,watched_at,source) VALUES(1,'a',100,'x'),(1,'a',300,'x'),(1,'b',200,'x')`)
	rows, err := st.DB.Query("EXPLAIN QUERY PLAN "+showEpisodesSQL, "Show", "a")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var a, b, c int
		var step string
		if err := rows.Scan(&a, &b, &c, &step); err != nil {
			t.Fatal(err)
		}
		if (strings.HasPrefix(step, "SEARCH") || strings.HasPrefix(step, "SCAN")) && !strings.Contains(step, "COVERING INDEX") {
			t.Errorf("opens records: %s", step)
		}
	}
	look := func(user string, plays, last int) {
		t.Helper()
		eps, err := st.ShowEpisodes(ctx, "Show", user)
		if err != nil || len(eps) != 2 {
			t.Fatalf("%+v %v", eps, err)
		}
		if sp, ep := eps[0], eps[1]; sp.Title != "Extra" || sp.IDs.TMDB != 21 || sp.IDs.TVDB != 22 || sp.Plays != 0 ||
			ep.Title != "Pilot" || ep.Plays != plays || ep.First != 100 && user != "b" || int(ep.Last) != last {
			t.Errorf("%q: %+v", user, eps)
		}
		eps[1].Plays = 99 // a caller's change stays its own
	}
	look("a", 2, 300)
	look("a", 2, 300)
	look("b", 1, 200)
	look("", 3, 300)
	do(`INSERT INTO plays(media_id,user,watched_at,source) VALUES(1,'a',400,'x')`)
	st.changed(ctx)
	look("a", 3, 400)
	for i := range 9 {
		_, _ = st.ShowEpisodes(ctx, fmt.Sprint("Show ", i), "")
	}
	if n := len(st.keptShows.shows); n > 5 {
		t.Errorf("%d shows kept", n)
	}
}

func TestYearIsReadyBeforeItIsOpened(t *testing.T) {
	st, do := namesDB(t)
	do(`INSERT INTO media(id,kind,title,updated_at) VALUES(1,'movie','A',1)`)
	do(`INSERT INTO plays(media_id,user,watched_at,source) VALUES(1,'a',?,'plex')`, time.Now().Unix())
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { st.KeepYear(ctx); close(done) }()
	n := 0
	for range 300 {
		st.yearMu.Lock()
		n = len(st.lastYear.plays)
		st.yearMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-done
	if n != 1 || st.yearAsked.Load() != 0 {
		t.Errorf("%d plays ready, asked %d", n, st.yearAsked.Load())
	}
}

// The Comics list walks its index in order and opens only the page's comics.
func TestComicsListIsNotSorted(t *testing.T) {
	ctx := context.Background()
	st, do := namesDB(t)
	for i, c := range [][3]string{{"saga", "10", ""}, {"Saga", "2", "B"}, {"Saga", "2", "A"}, {"Bone", "1", ""}, {"Zot", "1/2", ""}} {
		do(`INSERT INTO comics(ext_key,series,issue,variant,raw,imported_at) VALUES(?,?,?,?,'{"x":"y"}',1)`, i, c[0], c[1], c[2])
	}
	var got []string
	for off := 0; off < 6; off += 2 {
		page, err := st.Comics(ctx, ComicQuery{Limit: 2, Offset: off, NoRaw: off > 0})
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range page {
			got = append(got, c.Series+c.Issue+c.Variant)
			if (len(c.Raw) == 0) != (off > 0) {
				t.Errorf("offset %d: raw %v", off, c.Raw)
			}
		}
	}
	if want := []string{"Bone1", "Saga2A", "Saga2B", "saga10", "Zot1/2"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	steps := planOf(t, st, comicsSQL, "", false, 100, 0, 0, true)
	if !strings.Contains(steps, "COVERING INDEX comics_order") || strings.Count(steps, "TEMP B-TREE") > 1 {
		t.Errorf("sorts or opens every comic:\n%s", steps)
	}
}

func TestShelfSearchOpensOnlyWhatIsShown(t *testing.T) {
	st, _ := namesDB(t)
	steps := planOf(t, st, shelfSearchSQL, "%the%", "the", 8)
	if !strings.Contains(steps, "COVERING INDEX shelf_items_recent") {
		t.Errorf("opens every match:\n%s", steps)
	}
}

func planOf(t *testing.T, st *Store, q string, args ...any) string {
	t.Helper()
	rows, err := st.DB.Query("EXPLAIN QUERY PLAN "+q, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a, b, c int
		var step string
		if err := rows.Scan(&a, &b, &c, &step); err != nil {
			t.Fatal(err)
		}
		out = append(out, step)
	}
	return strings.Join(out, "\n")
}
