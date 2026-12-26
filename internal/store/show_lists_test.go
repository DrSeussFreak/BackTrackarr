package store

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"
)

// A long show reads the same from its list, and never from an old one.
func TestShowListIsNeverOld(t *testing.T) {
	ctx := context.Background()
	st, do := namesDB(t)
	item := func(n int, title string) *PlexItem {
		return &PlexItem{ServerID: "s", RatingKey: fmt.Sprint(n), SectionTitle: "TV", Type: "episode", Title: title, GrandparentTitle: "Long",
			ParentIndex: n / 10, Index: n % 10, ParentKey: fmt.Sprint("p", n/10),
			Data: []byte(fmt.Sprintf(`{"title":%q,"originallyAvailableAt":"2020-01-%02d","Guid":[{"id":"tvdb://%d"}],"summary":"x"}`, title, n%28+1, n))}
	}
	for n := range 40 {
		if _, err := st.SaveItem(ctx, item(n, fmt.Sprint("E", n))); err != nil {
			t.Fatal(err)
		}
	}
	listed := func() (has bool) {
		_ = st.DB.QueryRow(`SELECT list IS NOT NULL FROM plex_show_lists WHERE show='Long'`).Scan(&has)
		return has
	}
	same := func(what string) []PlexEntry {
		t.Helper()
		got, err := st.PlexEpisodes(ctx, "Long")
		want, err2 := st.readShow(ctx, "Long")
		if err != nil || err2 != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %v %v\n got %+v\nwant %+v", what, err, err2, got, want)
		}
		return got
	}
	eps := same("no list")
	if len(eps) != 40 || eps[3].Released != "2020-01-04" || string(eps[3].Raw) != `{"Guid":[{"id":"tvdb://3"}]}` || eps[20].Raw != nil {
		t.Fatalf("%d episodes, %+v", len(eps), eps[3])
	}
	for what, change := range map[string]func(){
		"nothing":      func() {},
		"seen":         func() { _ = st.TouchItems(ctx, "s", []string{"3"}) },
		"renamed":      func() { _, _ = st.SaveItem(ctx, item(5, "New name")) },
		"added":        func() { _, _ = st.SaveItem(ctx, item(77, "Added")) },
		"gone":         func() { do(`UPDATE plex_items SET deleted_at=1 WHERE rating_key='7'`) },
		"removed":      func() { do(`DELETE FROM plex_items WHERE rating_key='8'`) },
		"another show": func() { do(`UPDATE plex_items SET grandparent_title='Else' WHERE rating_key='9'`) },
		"restored": func() {
			do(`INSERT OR REPLACE INTO plex_items(id,server_id,rating_key,type,title,grandparent_title,seen_at) SELECT id,server_id,rating_key,type,'Restored',grandparent_title,1 FROM plex_items WHERE rating_key='12'`)
		},
	} {
		if _, err := st.makeShowList(ctx, "Long"); err != nil || !listed() {
			t.Fatalf("%s: no list: %v", what, err)
		}
		same(what + ", before")
		change()
		if keeps := what == "nothing" || what == "seen"; listed() != keeps {
			t.Errorf("%s: list kept: %v, want %v", what, listed(), keeps)
		}
		same(what)
	}
	// Changed while its list was being made: that one isn't saved.
	do(`UPDATE plex_show_lists SET list=NULL`)
	var rev int64
	_ = st.DB.QueryRow(`SELECT rev FROM plex_show_lists WHERE show='Long'`).Scan(&rev)
	do(`UPDATE plex_items SET title='Meanwhile' WHERE rating_key='14'`)
	do(`UPDATE plex_show_lists SET list=x'00' WHERE show='Long' AND rev=?`, rev)
	if listed() {
		t.Error("a list from before the change was saved")
	}
}

func TestShowListsAreMadeInTheBackground(t *testing.T) {
	st, do := namesDB(t)
	for n := range 40 {
		do(`INSERT INTO plex_items(server_id,rating_key,type,title,grandparent_title,parent_idx,idx,seen_at) VALUES('s',?,'episode','E',?,1,?,1)`, n, []string{"Long", "Short"}[n/35], n)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { st.KeepShowLists(ctx); close(done) }()
	for _, show := range []string{"Short", "Long", "Nothing"} {
		if _, err := st.PlexEpisodes(ctx, show); err != nil {
			t.Fatal(err)
		}
	}
	var shows string
	for range 300 {
		_ = st.DB.QueryRow(`SELECT COALESCE(group_concat(show),'') FROM plex_show_lists WHERE list IS NOT NULL`).Scan(&shows)
		if shows != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-done
	if shows != "Long" {
		t.Errorf("lists for %q, want only Long", shows)
	}
}
