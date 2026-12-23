package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// hiddenWords are in the names of things hidden from Kim: titles only in
// the Kids Plex library, and a book (the Books section).
var hiddenWords = regexp.MustCompile(`(?i)zanzibar|quokka|narwhal|kids`)

// TestHiddenNeverAppears: for a member with Books and one Plex library
// hidden, no page or API route mentions anything in them: not in notices
// either. Their totals are the owner's less exactly the hidden plays.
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
		`INSERT INTO media (id, kind, title, year, plex_guid, duration_s, updated_at) VALUES
			(1, 'movie', 'Open Film', 2020, 'plex://movie/open', 6000, 1), (2, 'movie', 'Zanzibar Film', 2021, 'plex://movie/z', 5000, 1)`,
		`INSERT INTO media (id, kind, title, show_title, season, episode, plex_guid, duration_s, updated_at) VALUES
			(3, 'episode', 'Pilot', 'Quokka Show', 1, 1, 'plex://episode/q1', 1500, 1)`,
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
	seedNotices(t, st)
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.PlexUser = "kim"
	a.Grants = []string{"history.everyone", "recs", "streaming", "notifications"}
	a.Denies = []string{"books", "plexlib:2"}
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	kim := signIn(t, h, "10.9.5.2", "kim", "kim-password-1")
	owner := signIn(t, h, "10.9.5.3", "admin", "s3cret-owner")
	checkHiddenNotices(t, owner, kim) // before the walk below marks them all seen
	extra := []string{"/search?q=Quok", "/search?q=Zanz", "/search?q=Narw", "/api/search?q=Quok",
		"/api/search?q=Zanz", "/api/search?q=Narw", "/history?user=bob", "/api/history?user=bob",
		"/history?q=Quok", "/library?q=Quok", "/requests", "/library?type=movie", "/show?t=Quokka+Show", "/api/show?t=Quokka+Show",
		"/title/2", "/title/3", "/api/title/2", "/api/title/3", "/stats?user=bob", "/api/stats?user=bob", "/?user=bob",
		"/api/reports?from=2025-01-01&to=2026-12-31", "/api/reports?from=2025-01-01&to=2026-12-31&user=bob", "/notices?show=all", "/api/notices/center?show=all", "/api/notices?after=0", "/notifications", "/year/2025", "/year/2025?user=bob"}
	for id := 1; id <= len(sweepNotices); id++ {
		extra = append(extra, fmt.Sprintf("/notices/%d", id), fmt.Sprintf("/api/notices/%d", id), fmt.Sprintf("/notices?undo=%d", id))
	}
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

	checkHiddenTotals(t, st, owner, kim)
}

// statsOf reads /api/stats as someone.
func statsOf(t *testing.T, c *client, user string) map[string]any {
	t.Helper()
	w := c.do(http.MethodGet, "/api/stats?user="+user, nil, map[string]string{"Accept": "application/json"})
	var out map[string]any
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("/api/stats?user=%s: %d %s", user, w.Code, w.Body.String())
	}
	return out
}

// checkHiddenTotals: every total Kim sees is the owner's less exactly the
// plays of titles only in the Kids library, worked out here straight from
// the tables.
func checkHiddenTotals(t *testing.T, st *store.Store, owner, kim *client) {
	t.Helper()
	for _, user := range []string{"", "kim", "bob"} {
		var plays, movies, episodes, secs int64
		err := st.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(m.kind='movie'),0), COALESCE(SUM(m.kind='episode'),0),
			COALESCE(SUM(m.duration_s),0) FROM plays p JOIN media m ON m.id=p.media_id
			WHERE m.plex_guid IN (SELECT guid FROM plex_items WHERE section_id='2')
			AND m.plex_guid NOT IN (SELECT guid FROM plex_items WHERE section_id<>'2') AND (?1='' OR p.user=?1)`, user).Scan(&plays, &movies, &episodes, &secs)
		if err != nil {
			t.Fatal(err)
		}
		if plays == 0 {
			t.Fatalf("user %q: the test needs hidden plays", user)
		}
		o, k := statsOf(t, owner, user), statsOf(t, kim, user)
		// Quokka Show is the one show anyone watched, and it is hidden.
		for key, hidden := range map[string]int64{"plays": plays, "movies": movies, "episodes": episodes, "seconds": secs, "shows": 1} {
			if diff := int64(o[key].(float64) - k[key].(float64)); diff != hidden {
				t.Errorf("user %q: %s is %v for the owner and %v for Kim: differ by %d, want the %d hidden", user, key, o[key], k[key], diff, hidden)
			}
		}
		var oy, ky int64
		for _, y := range o["years"].([]any) {
			oy += int64(y.(map[string]any)["plays"].(float64))
		}
		if ys, ok := k["years"].([]any); ok {
			for _, y := range ys {
				ky += int64(y.(map[string]any)["plays"].(float64))
			}
		}
		if oy-ky != plays {
			t.Errorf("user %q: plays by year differ by %d, want %d", user, oy-ky, plays)
		}
	}
	// The people list's counts on /api/me.
	people := func(c *client) map[string]float64 {
		w := c.do(http.MethodGet, "/api/me", nil, map[string]string{"Accept": "application/json"})
		var me struct {
			People []struct {
				Name  string  `json:"name"`
				Plays float64 `json:"plays"`
			} `json:"people"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &me)
		out := map[string]float64{}
		for _, p := range me.People {
			out[p.Name] = p.Plays
		}
		return out
	}
	op, kp := people(owner), people(kim)
	for name, want := range map[string]float64{"kim": 2, "bob": 2} {
		if _, ok := op[name]; !ok {
			continue // not a shown person in this test
		}
		if op[name]-kp[name] != want {
			t.Errorf("people list: %s has %v plays for the owner and %v for Kim, want %v fewer", name, op[name], kp[name], want)
		}
	}
}

// sweepNotices are logged as BackTrackarr would have: places kept with
// each, except one logged before places were (it has only its link).
var sweepNotices = []core.NoticeLog{
	{Title: "Watched: Quokka Show S01E01", From: "BackTrackarr", Status: "sent", URL: "/show?t=Quokka+Show", Place: core.NoticePlace{Libs: []string{"2"}}},
	{Title: "Grabbed: Zanzibar Film (2021)", From: "Radarr", Status: "sent", URL: "/find?kind=movie&q=Zanzibar+Film"},
	{Title: "Coming soon", From: "BackTrackarr", Status: "sent", Description: "Mon 8:00 pm · **Quokka Show** S01E02 (airs)\nTue · **Open Film** (digital release)",
		Lines: []core.NoticePlace{{Libs: []string{"2"}}, {Libs: []string{"1"}}}},
	{Title: "Grabbed: Narwhal Book", From: "Readarr", Status: "sent", Place: core.NoticePlace{Section: "books"}},
	{Title: "BackTrackarr backed itself up", From: "BackTrackarr", Status: "sent"},
	{Title: "Watched: Open Film (2020)", From: "BackTrackarr", Status: "sent", URL: "/find?kind=movie&q=Open+Film", Place: core.NoticePlace{Libs: []string{"1"}}},
}

func seedNotices(t *testing.T, st interface {
	SetKV(context.Context, string, string) error
}) {
	t.Helper()
	log := make([]core.NoticeLog, len(sweepNotices))
	for i, n := range sweepNotices {
		n.ID, n.At = int64(i+1), int64(1765000000+i)
		log[i] = n
	}
	b, _ := json.Marshal(log)
	if err := st.SetKV(context.Background(), "notify|log", string(b)); err != nil {
		t.Fatal(err)
	}
}

// checkHiddenNotices: Kim's notices leave out exactly those about hidden
// titles, and the bell counts only what she sees; the owner sees them all.
func checkHiddenNotices(t *testing.T, owner, kim *client) {
	t.Helper()
	center := func(c *client) (titles []string, desc string, unread int) {
		w := c.do(http.MethodGet, "/api/notices/center?show=all", nil, map[string]string{"Accept": "application/json"})
		var out struct {
			Items []struct {
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"items"`
			Unread int `json:"unread"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("/api/notices/center: %d %s", w.Code, w.Body.String())
		}
		for _, it := range out.Items {
			titles = append(titles, it.Title)
			desc += it.Description
		}
		return titles, desc, out.Unread
	}
	ot, odesc, ou := center(owner)
	kt, kdesc, ku := center(kim)
	if len(ot) != len(sweepNotices) || ou != len(sweepNotices) || !strings.Contains(odesc, "Quokka") {
		t.Errorf("owner sees %d notices (%d unread), want all %d: %q", len(ot), ou, len(sweepNotices), ot)
	}
	want := []string{"Watched: Open Film (2020)", "BackTrackarr backed itself up", "Coming soon"}
	if strings.Join(kt, "|") != strings.Join(want, "|") || ku != len(want) {
		t.Errorf("Kim sees %q (%d unread), want %q (%d)", kt, ku, want, len(want))
	}
	if !strings.Contains(kdesc, "Open Film") || hiddenWords.MatchString(kdesc) {
		t.Errorf("Kim's digest should keep Open Film's line and lose Quokka's: %q", kdesc)
	}
	w := kim.do(http.MethodGet, "/api/me", nil, map[string]string{"Accept": "application/json"})
	var me struct {
		Unread int `json:"unread_notices"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &me)
	if me.Unread != len(want) {
		t.Errorf("Kim's bell on /api/me says %d, want %d", me.Unread, len(want))
	}
	for _, id := range []int{1, 2, 4} {
		if w := kim.do(http.MethodGet, fmt.Sprintf("/api/notices/%d", id), nil, map[string]string{"Accept": "application/json"}); w.Code != http.StatusNotFound {
			t.Errorf("Kim opening hidden notice %d: %d, want 404", id, w.Code)
		}
		if w := kim.do(http.MethodPost, fmt.Sprintf("/api/notices/%d", id), strings.NewReader(`{"do":"dismiss"}`), map[string]string{"Accept": "application/json", "Content-Type": "application/json"}); w.Code != http.StatusNotFound {
			t.Errorf("Kim dismissing hidden notice %d: %d, want 404", id, w.Code)
		}
	}
}
