package store

import (
	"context"
	"testing"
)

// The lookups run side by side, and still answer in one order: films, shows,
// episodes, then books and games, with what is watched before what is only in
// Plex, and nothing twice.
func TestSearchKeepsItsOrder(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	for _, q := range []string{
		`INSERT INTO media(id,kind,title,year,plex_guid,updated_at) VALUES(1,'movie','Harbor',2001,'plex://movie/1',1)`,
		`INSERT INTO media(id,kind,title,show_title,season,episode,plex_guid,updated_at) VALUES(2,'episode','Harbor lights','Harbor Watch',1,2,'plex://episode/2',1)`,
		`INSERT INTO plays(media_id,user,watched_at,source) VALUES(1,'a',10,'plex'),(2,'a',11,'plex')`,
		`INSERT INTO plex_items(server_id,rating_key,type,guid,title,year,seen_at) VALUES('s','1','movie','plex://movie/1','Harbor',2001,1),('s','3','movie','plex://movie/3','Harbor Two',2004,1)`,
		`INSERT INTO plex_items(server_id,rating_key,type,guid,title,grandparent_title,parent_idx,idx,seen_at) VALUES
			('s','2','episode','plex://episode/2','Harbor lights','Harbor Watch',1,2,1),('s','4','episode','plex://episode/4','Harbor fog','Harbor Watch',1,3,1)`,
		`INSERT INTO shelf_items(media_type,source,ext_key,title,norm_key,first_seen,updated_at) VALUES('book','x','1','The Harbor','harbor',1,1)`,
	} {
		if _, err := st.DB.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"movie Harbor", "movie Harbor Two", "show Harbor Watch", "episode Harbor lights", "episode Harbor fog", "book The Harbor"}
	for range 20 {
		hits, err := st.Search(ctx, "harbor", 8)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, h := range hits {
			got = append(got, h.Kind+" "+h.Title)
		}
		if len(got) != len(want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("got %q, want %q", got, want)
			}
		}
	}
	gone, stop := context.WithCancel(ctx)
	stop()
	if _, err := st.Search(gone, "harbor", 8); err == nil {
		t.Error("a search nobody waits for any more should stop")
	}
}
