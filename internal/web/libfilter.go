package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// libFilter knows the shows and movies that are only in Plex libraries
// hidden from someone, for the places that name titles rather than point
// at them: Home's cards, For you, the calendar, show pages, now playing.
type libFilter struct {
	shows, movies, movieNames map[string]bool
}

func (f *libFilter) show(name string) bool {
	return f != nil && f.shows[strings.ToLower(strings.TrimSpace(name))]
}

func (f *libFilter) movie(title string, year int) bool {
	if f == nil {
		return false
	}
	t := strings.ToLower(strings.TrimSpace(title))
	if year > 0 {
		return f.movies[fmt.Sprint(t, "|", year)]
	}
	return f.movieNames[t]
}

// kind is a title of the kind given: show or episode (by show), movie.
func (f *libFilter) kind(kind, title string, year int) bool {
	switch kind {
	case "show", "episode":
		return f.show(title)
	case "movie":
		return f.movie(title, year)
	}
	return false
}

var libFilters = struct {
	sync.Mutex
	m map[string]libFilterHit
}{m: map[string]libFilterHit{}}

type libFilterHit struct {
	f  *libFilter
	at time.Time
}

// libFilterFor is nil when nothing is hidden from them. It is kept for a
// few minutes, as the archive changes slowly.
func (s *Server) libFilterFor(ctx context.Context, p permSet) *libFilter {
	hidden := p.hiddenLibList()
	if len(hidden) == 0 {
		return nil
	}
	key := fmt.Sprintf("%p|%s", s.st, strings.Join(hidden, ","))
	libFilters.Lock()
	hit, ok := libFilters.m[key]
	libFilters.Unlock()
	if ok && time.Since(hit.at) < 5*time.Minute {
		return hit.f
	}
	shows, movies, names, err := s.st.TitlesOnlyIn(ctx, hidden)
	if err != nil {
		return nil
	}
	f := &libFilter{shows: shows, movies: movies, movieNames: names}
	libFilters.Lock()
	libFilters.m[key] = libFilterHit{f: f, at: time.Now()}
	libFilters.Unlock()
	return f
}

func (s *Server) libFilterOf(r *http.Request) *libFilter {
	return s.libFilterFor(r.Context(), permsOf(r))
}

// forbidTitle refuses a show or movie that is only in hidden libraries.
func (s *Server) forbidTitle(w http.ResponseWriter, r *http.Request, typ, title string) {
	s.forbidden(w, r, libPrefix+s.st.TitleLibrary(r.Context(), typ, title))
}

// filterUpNext leaves out what is only in hidden libraries, on a copy.
func (f *libFilter) upNext(n *core.UpNext) *core.UpNext {
	if f == nil || n == nil {
		return n
	}
	c := *n
	c.Episodes, c.Movies, c.Soon = nil, nil, nil
	for _, e := range n.Episodes {
		if !f.show(e.Show) {
			c.Episodes = append(c.Episodes, e)
		}
	}
	for _, m := range n.Movies {
		if !f.movie(m.Title, m.Year) {
			c.Movies = append(c.Movies, m)
		}
	}
	c.Soon = f.soon(n.Soon)
	return &c
}

func (f *libFilter) soon(items []core.ComingSoon) []core.ComingSoon {
	if f == nil {
		return items
	}
	var out []core.ComingSoon
	for _, it := range items {
		if !f.kind(it.Kind, it.Title, 0) {
			out = append(out, it)
		}
	}
	return out
}

func (f *libFilter) recs(list []store.Rec) []store.Rec {
	if f == nil {
		return list
	}
	var out []store.Rec
	for _, it := range list {
		if !f.kind(it.Kind, it.Title, it.Year) {
			out = append(out, it)
		}
	}
	return out
}

func (f *libFilter) nowPlaying(rows []store.NowPlayingRow) []store.NowPlayingRow {
	if f == nil {
		return rows
	}
	var out []store.NowPlayingRow
	for _, row := range rows {
		m := row.Media
		if (m.Kind == "episode" && f.show(m.ShowTitle)) || (m.Kind == "movie" && f.movie(m.Title, m.Year)) {
			continue
		}
		out = append(out, row)
	}
	return out
}

func (f *libFilter) row(r RatedRow) bool {
	if r.Kind == "episode" {
		return f.show(r.Show)
	}
	return f.kind(r.Kind, r.Title, r.Year)
}

// card returns a Home card without what is only in hidden libraries. The
// cards are shared between people, so it changes a copy.
func (f *libFilter) card(v any) any {
	if f == nil {
		return v
	}
	keep := func(n int, drop func(int) bool) []int {
		var out []int
		for i := range n {
			if !drop(i) {
				out = append(out, i)
			}
		}
		return out
	}
	switch c := v.(type) {
	case *PickCard:
		n := *c
		n.Items = nil
		for _, i := range keep(len(c.Items), func(i int) bool { return f.kind(c.Items[i].Kind, c.Items[i].Title, c.Items[i].Year) }) {
			n.Items = append(n.Items, c.Items[i])
		}
		return &n
	case *WeekCard:
		n := *c
		n.Days = nil
		for _, d := range c.Days {
			d2 := d
			d2.Items = nil
			for _, it := range d.Items {
				if !f.kind(it.Kind, it.Title, 0) {
					d2.Items = append(d2.Items, it)
				}
			}
			n.Days = append(n.Days, d2)
		}
		return &n
	case *ForYouCard:
		n := *c
		n.Items = nil
		for _, it := range c.Items {
			if !f.kind(it.Kind, it.Title, it.Year) {
				n.Items = append(n.Items, it)
			}
		}
		return &n
	case *RatingsCard:
		n := *c
		n.Items = nil
		for _, it := range c.Items {
			if !f.row(it) {
				n.Items = append(n.Items, it)
			}
		}
		return &n
	case *OnThisDayCard:
		n := *c
		n.Years = nil
		for _, y := range c.Years {
			y2 := y
			y2.Plays = nil
			for _, it := range y.Plays {
				if !f.row(it) {
					y2.Plays = append(y2.Plays, it)
				}
			}
			if len(y2.Plays) > 0 || y.More > 0 {
				n.Years = append(n.Years, y2)
			}
		}
		return &n
	case *DroppedCard:
		n := *c
		n.Titles = nil
		for _, t := range c.Titles {
			if !f.show(t) {
				n.Titles = append(n.Titles, t)
			}
		}
		return &n
	case *AddedCard:
		n := *c
		n.Items = nil
		for _, it := range c.Items {
			if !f.kind(it.Kind, it.Title, it.Year) {
				n.Items = append(n.Items, it)
			}
		}
		return &n
	}
	return v
}

// named: a name in a list (a show, or a movie as "Title (Year)").
func (f *libFilter) named(name string) bool {
	if f == nil {
		return false
	}
	if f.show(name) || f.movie(name, 0) {
		return true
	}
	if i := strings.LastIndex(name, " ("); i > 0 && strings.HasSuffix(name, ")") {
		var y int
		if _, err := fmt.Sscan(name[i+2:len(name)-1], &y); err == nil {
			return f.movie(name[:i], y)
		}
	}
	return false
}

func (f *libFilter) names(in []store.NameCount) []store.NameCount {
	var out []store.NameCount
	for _, n := range in {
		if !f.named(n.Name) {
			out = append(out, n)
		}
	}
	return out
}

// stats leaves hidden titles out of the named lists, on a copy.
func (f *libFilter) stats(st *store.Stats) *store.Stats {
	if f == nil || st == nil {
		return st
	}
	c := *st
	c.TopShows, c.TopMovies, c.Rewatched = f.names(st.TopShows), f.names(st.TopMovies), f.names(st.Rewatched)
	return &c
}

func (f *libFilter) watchItems(in []store.WatchItem) []store.WatchItem {
	if f == nil {
		return in
	}
	var out []store.WatchItem
	for _, it := range in {
		if !f.kind(it.Kind, it.Title, it.Year) {
			out = append(out, it)
		}
	}
	return out
}

// play: a play of something only in hidden libraries.
func (f *libFilter) play(m model.Media) bool {
	if f == nil {
		return false
	}
	if m.Kind == "episode" {
		return f.show(m.ShowTitle)
	}
	return m.Kind == "movie" && f.movie(m.Title, m.Year)
}

// visibleUsers is everyone shown, with each person's play count less the
// plays hidden from whoever is asking.
func (s *Server) visibleUsers(ctx context.Context) ([]store.NameCount, error) {
	users, err := s.eng.VisibleUsers(ctx)
	if err != nil {
		return users, err
	}
	return s.st.UsersSeenBy(ctx, users, permsIn(ctx).hiddenLibList()), nil
}

// hiddenKey tells cached per-person cards apart by what is hidden.
func hiddenKey(p permSet) string {
	if l := p.hiddenLibList(); len(l) > 0 {
		return "|hide:" + strings.Join(l, ",")
	}
	return ""
}
