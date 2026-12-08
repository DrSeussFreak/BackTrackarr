package store

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// oldFollowed is the calendar's original query, kept to check the new one
// gives the same answer.
func oldFollowed(t *testing.T, s *Store, user string) map[string]bool {
	out := map[string]bool{}
	rows, err := s.DB.Query(`SELECT DISTINCT m.show_title FROM plays p JOIN media m ON m.id=p.media_id
		WHERE m.kind='episode' AND m.show_title IS NOT NULL AND (?1='' OR p.user=?1)`, user)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var x string
		rows.Scan(&x)
		out[strings.ToLower(x)] = true
	}
	rows.Close()
	items, err := s.WatchItems(context.Background(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		out[strings.ToLower(it.Title)] = true
	}
	return out
}

func TestFollowedTitlesMatchesOldQuery(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	at := time.Now().Add(-time.Hour)
	tx, _ := s.DB.Begin()
	for i := 0; i < 300; i++ {
		res, err := tx.Exec(`INSERT INTO media(kind,title,show_title,season,episode,updated_at) VALUES('episode',?,?,1,?,1)`,
			fmt.Sprintf("Ep %d", i), fmt.Sprintf("Show %d", i%40), i)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		if i%3 == 0 { // some shows have no plays at all
			continue
		}
		user := "ann"
		if i%2 == 0 {
			user = "bob"
		}
		tx.Exec(`INSERT INTO plays(media_id,user,watched_at,source) VALUES(?,?,?,'test')`, id, user, at.Unix()+int64(i))
	}
	tx.Exec(`INSERT INTO media(kind,title,year,updated_at) VALUES('movie','Some Movie',2020,1)`)
	tx.Commit()
	if _, _, err := s.AddWatchItem(ctx, WatchItem{Kind: "movie", Title: "On The List", Year: 2026, Source: "test"}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"", "ann", "bob", "nobody"} {
		got, err := s.FollowedTitles(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		if u == "ann" && (len(got) < 20 || !got["on the list"]) {
			t.Fatalf("ann: only %d titles", len(got))
		}
		if want := oldFollowed(t, s, u); !reflect.DeepEqual(got, want) {
			t.Errorf("user %q: got %d titles, want %d", u, len(got), len(want))
		}
	}
}
