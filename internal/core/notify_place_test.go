package core

import (
	"context"
	"slices"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// A notice keeps, when it is logged, the Plex libraries or section its
// title lives in, and the digest one per line; a notice about no title
// keeps none.
func TestNoticeKeepsItsPlace(t *testing.T) {
	ctx := context.Background()
	e, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{})
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO plex_items (server_id, rating_key, section_id, section_title, type, guid, title, year, seen_at) VALUES
		('srv', '1', '1', 'Films', 'movie', 'plex://movie/open', 'Open Film', 2020, 1),
		('srv', '2', '2', 'Kids', 'show', 'plex://show/q', 'Quokka Show', 2019, 1),
		('srv', '3', '3', 'More', 'show', 'plex://show/q2', 'Quokka Show', 2019, 1)`); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		n    Notice
		want NoticePlace
	}{
		{Notice{Title: "Watched", URL: "/show?t=Quokka+Show"}, NoticePlace{Libs: []string{"2", "3"}}},
		{Notice{Title: "Grabbed", About: &NoticeAbout{Kind: "movie", Title: "Open Film", Year: 2020}}, NoticePlace{Libs: []string{"1"}}},
		{Notice{Title: "Grabbed", URL: "/find?kind=movie&q=Open+Film"}, NoticePlace{Libs: []string{"1"}}},
		{Notice{Title: "Grabbed", About: &NoticeAbout{Kind: "book", Title: "Someone"}}, NoticePlace{Section: "books"}},
		{Notice{Title: "Grabbed", About: &NoticeAbout{Kind: "movie", Title: "Not In Plex"}}, NoticePlace{}},
		{Notice{Title: "Backed up", URL: "/health"}, NoticePlace{}},
	} {
		id := e.logNotice(ctx, c.n, "", "sent", "")
		l, _ := e.NoticeByID(ctx, id)
		if !slices.Equal(l.Place.Libs, c.want.Libs) || l.Place.Section != c.want.Section {
			t.Errorf("%+v: place %+v, want %+v", c.n, l.Place, c.want)
		}
	}
	id := e.logNotice(ctx, Notice{Title: "Coming soon", Description: "a\nb", Lines: []NoticeAbout{{Kind: "episode", Title: "Quokka Show"}, {Kind: "movie", Title: "Open Film"}}}, "", "sent", "")
	l, _ := e.NoticeByID(ctx, id)
	if len(l.Lines) != 2 || !slices.Equal(l.Lines[0].Libs, []string{"2", "3"}) || !slices.Equal(l.Lines[1].Libs, []string{"1"}) {
		t.Errorf("digest lines: %+v", l.Lines)
	}
}
