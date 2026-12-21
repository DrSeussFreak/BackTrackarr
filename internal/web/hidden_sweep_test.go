package web

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// hiddenWords are in the names of things hidden from Kim: titles only in
// the Kids Plex library, and a book (the Books section).
var hiddenWords = regexp.MustCompile(`(?i)zanzibar|quokka|narwhal|kids`)

// TestHiddenNeverAppears: for a member with Books and one Plex library
// hidden, no page or API route mentions anything in them.
func TestHiddenNeverAppears(t *testing.T) {
	s, h, st := newPermServer(t)
	ctx := context.Background()
	now := "1765000000"
	for _, q := range []string{
		`INSERT INTO plex_items (server_id, rating_key, section_id, section_title, type, guid, title, year, seen_at, added_at) VALUES
			('srv', '1', '1', 'Films', 'movie', 'plex://movie/open', 'Open Film', 2020, 1, ` + now + `),
			('srv', '2', '2', 'Kids', 'movie', 'plex://movie/z', 'Zanzibar Film', 2021, 1, ` + now + `),
			('srv', '3', '2', 'Kids', 'show', 'plex://show/q', 'Quokka Show', 2019, 1, ` + now + `),
			('srv', '4', '2', 'Kids', 'episode', 'plex://episode/q1', 'Pilot', 2019, 1, ` + now + `)`,
		`UPDATE plex_items SET grandparent_title = 'Quokka Show' WHERE rating_key = '4'`,
		`INSERT INTO plex_lists (server_id, kind, owner, rating_key, section_id, title, seen_at) VALUES ('srv', 'collection', '', 'c1', '2', 'Quokka Collection', 1)`,
		`INSERT INTO media (id, kind, title, year, plex_guid, updated_at) VALUES
			(1, 'movie', 'Open Film', 2020, 'plex://movie/open', 1), (2, 'movie', 'Zanzibar Film', 2021, 'plex://movie/z', 1)`,
		`INSERT INTO media (id, kind, title, show_title, season, episode, plex_guid, updated_at) VALUES
			(3, 'episode', 'Pilot', 'Quokka Show', 1, 1, 'plex://episode/q1', 1)`,
		`INSERT INTO plays (media_id, user, watched_at, source) VALUES
			(1, 'kim', ` + now + `, 'test'), (2, 'kim', ` + now + `, 'test'), (3, 'kim', ` + now + `, 'test'),
			(2, 'bob', ` + now + `, 'test'), (3, 'bob', ` + now + `, 'test')`,
		`INSERT INTO ratings (media_id, user, rating, rated_at) VALUES (2, 'kim', 9, ` + now + `), (3, 'bob', 8, ` + now + `)`,
		`INSERT INTO watch_items (kind, title, norm, year, added_at) VALUES ('show', 'Quokka Show', 'quokka show', 2019, ` + now + `), ('movie', 'Open Film', 'open film', 2020, ` + now + `)`,
		`INSERT INTO requests (user, kind, title, detail, perm, status, created_at) VALUES ('kim', 'access', '', '', 'plexlib:2', 'waiting', 1)`,
		`INSERT INTO shelf_items (media_type, source, ext_key, title, norm_key, first_seen, updated_at) VALUES ('book', 'test', 'n1', 'Narwhal Book', 'narwhal book', 1, 1)`,
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.PlexUser = "kim"
	a.Grants = []string{"history.everyone", "recs", "streaming"}
	a.Denies = []string{"books", "plexlib:2"}
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	kim := signIn(t, h, "10.9.5.2", "kim", "kim-password-1")
	extra := []string{"/search?q=Quok", "/search?q=Zanz", "/search?q=Narw", "/api/search?q=Quok",
		"/api/search?q=Zanz", "/api/search?q=Narw", "/history?user=bob", "/api/history?user=bob",
		"/history?q=Quok", "/library?q=Quok", "/requests", "/library?type=movie", "/show?t=Quokka+Show", "/api/show?t=Quokka+Show",
		"/title/2", "/title/3", "/api/title/2", "/api/title/3", "/stats?user=bob", "/api/stats?user=bob", "/?user=bob"}
	seen := 0
	for _, p := range s.adminMux.patterns {
		method, path := concrete(p)
		if method != http.MethodGet {
			continue
		}
		extra = append(extra, path)
	}
	for _, path := range extra {
		for _, accept := range []string{"text/html", "application/json"} {
			w := kim.do(http.MethodGet, path, nil, map[string]string{"Accept": accept})
			if w.Code >= 500 {
				continue // a route that needs a service the test has none of
			}
			seen++
			if m := hiddenWords.FindString(w.Body.String()); m != "" {
				body := w.Body.String()
				i := strings.Index(strings.ToLower(body), strings.ToLower(m))
				t.Errorf("GET %s (%s): %d mentions %q: …%s…", path, accept, w.Code, m, body[max(0, i-120):min(len(body), i+60)])
			}
		}
	}
	if seen < 100 {
		t.Fatalf("only %d responses checked", seen)
	}
}
