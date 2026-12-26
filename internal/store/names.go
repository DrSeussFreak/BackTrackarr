package store

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
)

// Search looks through every name there is on each key pressed. On a slow
// disk that takes seconds with 200,000 titles, whatever the index, so the
// names are kept in memory: about 40 bytes each, in a few large pieces.
//
// They only say where to look. What is shown is read from the database by its
// number, so a title that was renamed, deleted or moved to a hidden library
// since is never shown from memory. Titles added since are read before each
// search; a new name for an old title is found after the next reading of all.

const (
	namesEvery = 10 * time.Minute // read again this often while people search
	namesIdle  = 6 * time.Hour    // and this often when nobody does
)

type nameRow struct {
	id, off         uint32 // off: where its name starts in text
	n               int32  // plays, or the year for a title in Plex
	show            int32  // an episode's show, in names.shows
	season, episode int32
	known           bool // in Plex and recorded here: found there instead
}

// nameSet is the names of one kind, in lower case, one to a line.
type nameSet struct {
	text []byte
	rows []nameRow
}

// lowerName is SQLite's lower(): A to Z only, as LIKE compares.
func lowerName(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		case r == '\n':
			return ' '
		}
		return r
	}, s)
}

func (n *nameSet) add(name string, r nameRow) {
	r.off = uint32(len(n.text))
	n.text = append(append(n.text, lowerName(name)...), '\n')
	n.rows = append(n.rows, r)
}

func (n *nameSet) name(i int) []byte {
	end := len(n.text)
	if i+1 < len(n.rows) {
		end = int(n.rows[i+1].off)
	}
	return n.text[n.rows[i].off : end-1]
}

// find lists the rows whose name has q in it, the exact name first, then
// those starting with it, then by less.
func (n *nameSet) find(q string, less func(a, b int) int) []int {
	type hit struct{ i, rank int }
	var hits []hit
	needle := []byte(q)
	for at := 0; at < len(n.text); {
		p := bytes.Index(n.text[at:], needle)
		if p < 0 {
			break
		}
		at += p
		i := sort.Search(len(n.rows), func(i int) bool { return int(n.rows[i].off) > at }) - 1
		if !n.rows[i].known {
			rank := 2
			if at == int(n.rows[i].off) {
				if rank = 1; len(n.name(i)) == len(q) {
					rank = 0
				}
			}
			hits = append(hits, hit{i, rank})
		}
		at = int(n.rows[i].off) + len(n.name(i)) + 1
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Or(a.rank-b.rank, less(a.i, b.i)) })
	out := make([]int, len(hits))
	for k, h := range hits {
		out[k] = h.i
	}
	return out
}

func (n *nameSet) byName(a, b int) int { return bytes.Compare(n.name(a), n.name(b)) }

type names struct {
	at                time.Time
	maxMedia, maxPlex int64
	movie, episode    nameSet
	show              nameSet // rows' id is their place in shows
	shows             []string
	showAt            map[string]int32
	plex              map[string]*nameSet
}

var plexNameKinds = []string{"movie", "show", "episode", "album"}

// KeepNames reads the names and keeps them up to date until ctx ends.
func (s *Store) KeepNames(ctx context.Context) {
	t := time.NewTicker(namesEvery)
	defer t.Stop()
	for {
		s.namesMu.Lock()
		due := s.names == nil || s.namesUsed || time.Since(s.names.at) > namesIdle
		s.namesUsed = false
		s.namesMu.Unlock()
		if due {
			_ = s.readNames(ctx) // on failure the last ones stay, or search reads the database
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Store) readNames(ctx context.Context) error {
	n := &names{at: time.Now(), showAt: map[string]int32{}, plex: map[string]*nameSet{}}
	for _, k := range plexNameKinds {
		n.plex[k] = &nameSet{}
	}
	if err := s.addNames(ctx, n, true); err != nil {
		return err
	}
	for _, set := range []*nameSet{&n.movie, &n.show, &n.episode, n.plex["movie"], n.plex["show"], n.plex["episode"], n.plex["album"]} {
		set.text, set.rows = slices.Clone(set.text), slices.Clone(set.rows) // without the room left for growing
	}
	s.namesMu.Lock()
	s.names = n
	s.namesMu.Unlock()
	return nil
}

// addNames adds the titles with a higher number than the last one read.
func (s *Store) addNames(ctx context.Context, n *names, all bool) error {
	var media, plex int64
	if err := s.DB.QueryRowContext(ctx, `SELECT COALESCE((SELECT MAX(id) FROM media),0), COALESCE((SELECT MAX(id) FROM plex_items),0)`).Scan(&media, &plex); err != nil {
		return err
	}
	each := func(q string, arg any, row func(*sql.Rows) error) error {
		rows, err := s.DB.QueryContext(ctx, q, arg)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if err := row(rows); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	// The first reading goes through the indexes, which hold no more than
	// this; later ones go by number.
	from := func(index string) string {
		if all {
			return "INDEXED BY " + index
		}
		return "NOT INDEXED"
	}
	if media > n.maxMedia {
		plays := make([]int32, media+1)
		if all {
			if err := each(`SELECT media_id, COUNT(*) FROM plays WHERE media_id<=? GROUP BY media_id`, media, func(r *sql.Rows) error {
				var id int64
				var c int32
				err := r.Scan(&id, &c)
				if err == nil {
					plays[id] = c
				}
				return err
			}); err != nil {
				return err
			}
		}
		if err := each(`SELECT id, title FROM media `+from("media_title")+` WHERE kind='movie' AND id>?`, n.maxMedia, func(r *sql.Rows) error {
			var id int64
			var title string
			err := r.Scan(&id, &title)
			if err == nil && id <= media {
				n.movie.add(title, nameRow{id: uint32(id), n: plays[id]})
			}
			return err
		}); err != nil {
			return err
		}
		if err := each(`SELECT id, title, COALESCE(show_title,''), COALESCE(season,0), COALESCE(episode,0)
			FROM media `+from("media_episodes")+` WHERE kind='episode' AND id>?`, n.maxMedia, func(r *sql.Rows) error {
			var id int64
			var title, show string
			e := nameRow{}
			if err := r.Scan(&id, &title, &show, &e.season, &e.episode); err != nil || id > media {
				return err
			}
			at, ok := n.showAt[show]
			if !ok {
				at = int32(len(n.shows))
				n.showAt[show], n.shows = at, append(n.shows, show)
				n.show.add(show, nameRow{id: uint32(at), known: show == ""})
			}
			n.show.rows[at].n += plays[id]
			e.id, e.show = uint32(id), at
			n.episode.add(title, e)
			return nil
		}); err != nil {
			return err
		}
		n.maxMedia = media
	}
	if plex > n.maxPlex {
		if err := each(`SELECT id, type, title, COALESCE(year,0), guid<>'' AND EXISTS(SELECT 1 FROM media WHERE plex_guid=plex_items.guid)
			FROM plex_items `+from("plex_items_report")+` WHERE deleted_at IS NULL AND type IN ('movie','show','episode','album') AND title<>'' AND id>?`,
			n.maxPlex, func(r *sql.Rows) error {
				var id int64
				var kind, title string
				var p nameRow
				var known sql.NullBool
				if err := r.Scan(&id, &kind, &title, &p.n, &known); err != nil || id > plex {
					return err
				}
				p.id, p.known = uint32(id), known.Bool
				n.plex[kind].add(title, p)
				return nil
			}); err != nil {
			return err
		}
		n.maxPlex = plex
	}
	return nil
}

// searchNames is one group of a search from memory; ok is false when the names
// haven't been read yet.
func (s *Store) searchNames(ctx context.Context, kind, q string, limit int, hidden []string) (hits []SearchHit, ok bool, err error) {
	low := lowerName(q)
	s.namesMu.Lock()
	n := s.names
	if n == nil {
		s.namesMu.Unlock()
		return nil, false, nil
	}
	s.namesUsed = true
	// Finished even when the next key was pressed: half of it can't be kept.
	addCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	err = s.addNames(addCtx, n, false)
	stop()
	if err != nil {
		s.names = nil // it may have some of them twice now
		s.namesMu.Unlock()
		return nil, false, ctx.Err()
	}
	var here []int64
	var shows []string
	var showPlays []int
	set := n.plex[kind]
	switch kind {
	case "movie":
		m := &n.movie
		for _, i := range m.find(low, func(a, b int) int { return cmp.Or(cmp.Compare(m.rows[b].n, m.rows[a].n), m.byName(a, b)) }) {
			here = append(here, int64(m.rows[i].id))
		}
	case "show":
		m := &n.show
		for _, i := range m.find(low, func(a, b int) int { return cmp.Or(cmp.Compare(m.rows[b].n, m.rows[a].n), m.byName(a, b)) }) {
			shows, showPlays = append(shows, n.shows[m.rows[i].id]), append(showPlays, int(m.rows[i].n))
		}
	case "episode":
		if len(q) < 3 {
			s.namesMu.Unlock()
			return nil, true, nil
		}
		m := &n.episode
		for _, i := range m.find(low, func(a, b int) int {
			x, y := m.rows[a], m.rows[b]
			return cmp.Or(strings.Compare(n.shows[x.show], n.shows[y.show]), cmp.Compare(x.season, y.season), cmp.Compare(x.episode, y.episode))
		}) {
			here = append(here, int64(m.rows[i].id))
		}
	}
	inPlex := set.find(low, func(a, b int) int { return cmp.Or(set.byName(a, b), cmp.Compare(set.rows[a].n, set.rows[b].n)) })
	ids := make([]int64, len(inPlex))
	for k, i := range inPlex {
		ids[k] = int64(set.rows[i].id)
	}
	s.namesMu.Unlock()

	// From here on everything is read afresh, a few titles by their number.
	still := func(title string) bool { return strings.Contains(lowerName(title), low) }
	for _, id := range here {
		if len(hits) == limit {
			break
		}
		h := SearchHit{Kind: kind, ID: id}
		if kind == "movie" {
			err = s.DB.QueryRowContext(ctx, `SELECT title, COALESCE(year,0), (SELECT COUNT(*) FROM plays WHERE media_id=media.id) FROM media WHERE id=? AND kind='movie'`, id).
				Scan(&h.Title, &h.Year, &h.Plays)
		} else {
			err = s.DB.QueryRowContext(ctx, `SELECT title, COALESCE(show_title,''), COALESCE(season,0), COALESCE(episode,0) FROM media WHERE id=? AND kind='episode'`, id).
				Scan(&h.Title, &h.Show, &h.Season, &h.Episode)
			h.Sub = h.Show
		}
		if errors.Is(err, sql.ErrNoRows) || err == nil && !still(h.Title) {
			continue
		}
		if err != nil {
			return nil, true, err
		}
		hits = append(hits, h)
	}
	for k, t := range shows {
		if len(hits) == limit {
			break
		}
		var is bool
		if err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM media WHERE show_title=? AND kind='episode')`, t).Scan(&is); err != nil {
			return nil, true, err
		}
		if is {
			hits = append(hits, SearchHit{Kind: "show", Title: t, Plays: showPlays[k]})
		}
	}
	more, err := s.plexHits(ctx, kind, limit, hits, len(ids), func(i int) (f plexFound, ok bool, err error) {
		f = plexFound{SearchHit: SearchHit{Kind: kind, InPlex: true}, item: ids[i]}
		err = s.DB.QueryRowContext(ctx, `SELECT title, COALESCE(year,0), COALESCE(guid,''), COALESCE(grandparent_title,''), COALESCE(section_id,'')
			FROM plex_items WHERE id=? AND type=? AND title IS NOT NULL AND deleted_at IS NULL`, ids[i], kind).Scan(&f.Title, &f.Year, &f.guid, &f.Show, &f.section)
		if errors.Is(err, sql.ErrNoRows) {
			return f, false, nil
		}
		return f, err == nil && still(f.Title) && (f.section == "" || !slices.Contains(hidden, f.section)), err
	}, func(i int) { // recorded here after all: passed over from now on
		s.namesMu.Lock()
		if s.names == n {
			set.rows[inPlex[i]].known = true
		}
		s.namesMu.Unlock()
	})
	return append(hits, more...), true, err
}
