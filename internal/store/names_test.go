package store

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"testing"
)

func namesDB(t *testing.T) (*Store, func(string, ...any)) {
	st := openTest(t)
	return st, func(q string, args ...any) {
		t.Helper()
		if _, err := st.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
}

// Search answers the same from memory as from the database.
func TestSearchFromMemoryMatchesTheDatabase(t *testing.T) {
	ctx := context.Background()
	st, do := namesDB(t)
	r := rand.New(rand.NewSource(7))
	words := []string{"the", "night", "ronin", "heat", "blue", "été", "of", "100%", "a_b", "stone"}
	for i := range 1500 {
		title := fmt.Sprintf("%s %s %d", words[r.Intn(10)], words[r.Intn(10)], i)
		kind, show, sn, en := "episode", any(fmt.Sprintf("%s show %d", words[i%10], i%40)), any(i%7), any(i)
		if i%4 == 0 {
			kind, show, sn, en = "movie", nil, nil, nil
		}
		guid := fmt.Sprintf("plex://%s/%d", kind, i)
		if i%5 != 0 {
			do(`INSERT INTO media(kind,title,show_title,season,episode,plex_guid,year,updated_at) VALUES(?,?,?,?,?,?,2001,1)`, kind, title, show, sn, en, guid)
			for p := range r.Intn(3) {
				do(`INSERT INTO plays(media_id,user,watched_at,source) SELECT MAX(id),'a',?,'plex' FROM media`, 1000+i*10+p)
			}
		}
		if i%3 == 0 {
			do(`INSERT INTO plex_items(server_id,rating_key,section_id,type,guid,title,year,grandparent_title,parent_title,parent_idx,idx,seen_at) VALUES('s',?,?,?,?,?,2001,?,'Someone',?,?,1)`,
				i, fmt.Sprint(i%2), []string{kind, kind, "album"}[r.Intn(3)], guid, title, show, sn, en)
		}
		if i%60 == 0 {
			do(`INSERT INTO plex_items(server_id,rating_key,section_id,type,guid,title,year,seen_at) VALUES('s',?,'1','show',?,?,2001,1)`, 100000+i, fmt.Sprintf("plex://show/%d", i), fmt.Sprintf("%s show %d", words[i%10], i%40+i%120))
		}
	}
	qs := []string{"the", "THE", "ronin", "t", "ni", "blue night", "%", "a_b", "été", "show 1", "stone 7", "nothing here", "12"}
	ask := func() (out [][]SearchHit) {
		for _, q := range qs {
			for _, hidden := range [][]string{nil, {"1"}} {
				hits, err := st.Search(ctx, q, 8, hidden...)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, hits)
			}
		}
		return out
	}
	want := ask()
	if err := st.readNames(ctx); err != nil {
		t.Fatal(err)
	}
	for round := range 2 { // the second passes over what the first found recorded
		for i, got := range ask() {
			if !reflect.DeepEqual(got, want[i]) {
				t.Errorf("round %d, %q: from memory\n%+v\nfrom the database\n%+v", round, qs[i/2], got, want[i])
			}
		}
	}
}

// What is in memory can be old: it is never shown without being looked up.
func TestSearchFromMemoryStaysTrue(t *testing.T) {
	st, do := namesDB(t)
	do(`INSERT INTO media(id,kind,title,updated_at) VALUES(1,'movie','Harbor One',1),(2,'movie','Harbor Two',1),(3,'movie','Harbor Three',1)`)
	do(`INSERT INTO plex_items(id,server_id,rating_key,section_id,type,title,year,seen_at) VALUES(1,'s','1','1','movie','Harbor Four',2001,1),(2,'s','2','1','movie','Harbor Five',2001,1)`)
	if err := st.readNames(context.Background()); err != nil {
		t.Fatal(err)
	}
	do(`DELETE FROM media WHERE id=1`)
	do(`UPDATE media SET title='Quay' WHERE id=2`)
	do(`UPDATE plex_items SET deleted_at=1 WHERE id=1`)
	do(`UPDATE plex_items SET section_id='9' WHERE id=2`)
	do(`INSERT INTO media(id,kind,title,updated_at) VALUES(4,'movie','Harbor Six',1)`)
	do(`INSERT INTO plex_items(id,server_id,rating_key,section_id,type,title,year,seen_at) VALUES(3,'s','3','1','movie','Harbor Seven',2001,1)`)
	gone, stop := context.WithCancel(context.Background())
	stop()
	st.Search(gone, "harbor", 8) // the next key was pressed
	if st.names == nil {
		t.Error("a search given up on threw the names away")
	}
	hits, err := st.Search(context.Background(), "harbor", 8, "9")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hits {
		got = append(got, h.Title)
	}
	slices.Sort(got)
	if want := []string{"Harbor Seven", "Harbor Six", "Harbor Three"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
