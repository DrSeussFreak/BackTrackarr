package web

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The optional Home cards. Each is worked out on first view only (never at
// startup), kept for a while, and worked out again behind the page once it
// is old. A card seen for the first time waits at most homeWait; after that
// it says it's working it out and the page goes on.

// PickCard is a few unwatched watchlist titles in a random order. The page
// shows the first; Another steps to the next.
type PickCard struct {
	User  string     `json:"user"`
	Items []PickItem `json:"items"`
	Total int        `json:"total"` // unwatched titles on the watchlist
}

type PickItem struct {
	store.WatchItem
	Poster string `json:"poster,omitempty"`
}

// URL is the title's page here.
func (p PickItem) URL() string {
	switch {
	case p.Kind == "show":
		return showURL(p.Title, -1)
	case p.MediaID > 0:
		return fmt.Sprintf("/title/%d", p.MediaID)
	}
	return findURL("movie", p.Title)
}

// WeekCard is the next 7 days of the calendar, the person's titles only.
type WeekCard struct {
	User    string    `json:"user"`
	Days    []WeekDay `json:"days"`
	NoArr   bool      `json:"no_arr,omitempty"`
	Problem string    `json:"problem,omitempty"`
}

type WeekDay struct {
	Label string    `json:"label"` // Today, Tomorrow, Friday
	Date  string    `json:"date"`  // 2026-12-09
	Items []calItem `json:"items"`
}

// ForYouCard is the top recommendations.
type ForYouCard struct {
	User  string       `json:"user"`
	Items []ForYouItem `json:"items"`
}

type ForYouItem struct {
	store.Rec
	Poster string `json:"poster,omitempty"`
}

// URL is the title's page here.
func (f ForYouItem) URL() string {
	if f.Kind == "show" {
		return showURL(f.Title, -1)
	}
	return findURL("movie", f.Title)
}

// RatingsCard is the latest ratings.
type RatingsCard struct {
	Items []RatedRow `json:"items"`
}

type RatedRow struct {
	MediaID int64   `json:"media_id"`
	Kind    string  `json:"kind"`
	Title   string  `json:"title"`
	Show    string  `json:"show,omitempty"`
	Year    int     `json:"year,omitempty"`
	Season  int     `json:"season,omitempty"`
	Episode int     `json:"episode,omitempty"`
	User    string  `json:"user"`
	Rating  float64 `json:"rating"`
	At      int64   `json:"at"`
}

// Name is how the row reads: the movie, or the show and episode.
func (r RatedRow) Name() string {
	if r.Kind == "episode" && r.Show != "" {
		return fmt.Sprintf("%s S%02dE%02d", r.Show, r.Season, r.Episode)
	}
	return r.Title
}

// MonthCard is this month so far against last month.
type MonthCard struct {
	Month       string `json:"month"`      // December
	LastMonth   string `json:"last_month"` // November
	Plays       int    `json:"plays"`
	Seconds     int64  `json:"seconds"`
	LastPlays   int    `json:"last_plays"`   // last month up to the same day
	LastSeconds int64  `json:"last_seconds"` // last month up to the same day
	LastTotal   int    `json:"last_total"`   // all of last month
}

// Hours is this month's time watched, to one decimal under 10 hours.
func (m MonthCard) Hours() string { return hoursText(m.Seconds) }

// LastHours is last month's time to the same day.
func (m MonthCard) LastHours() string { return hoursText(m.LastSeconds) }

func hoursText(sec int64) string {
	h := float64(sec) / 3600
	if h < 10 {
		return fmt.Sprintf("%.1f h", h)
	}
	return num(int64(h+0.5)) + " h"
}

// OnThisDayCard is what was watched on today's date in earlier years.
type OnThisDayCard struct {
	Date  string      `json:"date"` // 9 December
	Years []OnThisDay `json:"years"`
}

type OnThisDay struct {
	Year  int        `json:"year"`
	Ago   int        `json:"ago"`
	Plays []RatedRow `json:"plays"` // At is when it was played; Rating is unused
	More  int        `json:"more,omitempty"`
}

// DroppedCard is how many shows a person dropped.
type DroppedCard struct {
	User   string   `json:"user"`
	Count  int      `json:"count"`
	Titles []string `json:"titles"`
}

// AddedCard is what arrived in Plex most recently, from the archive.
type AddedCard struct {
	Items []AddedRow `json:"items"`
}

type AddedRow struct {
	Kind     string `json:"kind"` // movie | show
	Title    string `json:"title"`
	Year     int    `json:"year,omitempty"`
	Episodes int    `json:"episodes,omitempty"` // new episodes of a show
	AddedAt  int64  `json:"added_at"`
	Poster   string `json:"poster,omitempty"`
}

// URL is the title's page here.
func (a AddedRow) URL() string {
	if a.Kind == "show" {
		return showURL(a.Title, -1)
	}
	return findURL("movie", a.Title)
}

// ---------- the cache ----------

var cardCache = struct {
	sync.Mutex
	m    map[string]cardHit
	busy map[string]chan struct{}
}{m: map[string]cardHit{}, busy: map[string]chan struct{}{}}

type cardHit struct {
	v  any // nil: couldn't be worked out
	at time.Time
}

// cardWork lets one card be worked out at a time, so a cold Home with many
// cards doesn't read the database many ways at once on a small container.
var cardWork = make(chan struct{}, 1)

// cardKeep is how long each card is shown before it is worked out again.
var cardKeep = map[string]time.Duration{
	"pick": 30 * time.Minute, "week": 15 * time.Minute, "foryou": 30 * time.Minute, "ratings": 2 * time.Minute,
	"month": 5 * time.Minute, "onthisday": time.Hour, "dropped": time.Minute, "added": 15 * time.Minute,
}

// cardForget is when a card nobody looked at again is let go.
const cardForget = 6 * time.Hour

// cardTask is one card being fetched for a page.
type cardTask struct {
	id   string
	hit  cardHit
	ok   bool
	done chan struct{}
	key  string
}

// cardKey is where a card is kept: per store (tests run many), card and
// person.
func (s *Server) cardKey(id, who string) string { return fmt.Sprintf("%p|%s|%s", s.st, id, who) }

// cardStart returns a card already worked out, and starts working it out
// behind the page when there is none or it is old.
func (s *Server) cardStart(id, who string, fill func(context.Context) (any, error)) *cardTask {
	key := s.cardKey(id, who)
	t := &cardTask{id: id, key: key}
	cardCache.Lock()
	defer cardCache.Unlock()
	t.hit, t.ok = cardCache.m[key]
	if t.ok && time.Since(t.hit.at) < cardKeep[id] {
		return t
	}
	t.done = cardCache.busy[key]
	if t.done != nil {
		return t
	}
	done := make(chan struct{})
	t.done = done
	cardCache.busy[key] = done
	go func() {
		defer close(done)
		cardWork <- struct{}{}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		v, err := fill(ctx)
		cancel()
		<-cardWork
		if err != nil {
			s.log.Warn("home card", "card", id, "err", err)
			v = nil
		}
		now := time.Now()
		cardCache.Lock()
		for k, h := range cardCache.m { // yesterday's On this day, people no longer looked at
			if now.Sub(h.at) > cardForget {
				delete(cardCache.m, k)
			}
		}
		cardCache.m[key] = cardHit{v: v, at: now}
		delete(cardCache.busy, key)
		cardCache.Unlock()
	}()
	return t
}

// wait returns the card: the one already there, or the new one if it
// arrives before deadline. pending says it is still being worked out.
func (t *cardTask) wait(ctx context.Context, deadline time.Time) (v any, pending bool) {
	if t.ok {
		return t.hit.v, false
	}
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case <-t.done:
		cardCache.Lock()
		hit := cardCache.m[t.key]
		cardCache.Unlock()
		return hit.v, false
	case <-timer.C:
	case <-ctx.Done():
	}
	return nil, true
}

// homeCards works out the optional cards that are on this Home, and only
// those: a card nobody added costs nothing. user is the person picked at the
// top ("" for everyone); nextFor is the one person the personal cards are
// for, as with Continue watching.
//
// It returns each card's data by id, and the ids still being worked out.
// A card in neither couldn't be worked out.
func (s *Server) homeCards(ctx context.Context, layout []HomeSection, user, nextFor string, tm *steps) (map[string]any, map[string]bool) {
	if ctx.Value(noCardsKey{}) != nil {
		return nil, nil
	}
	var tasks []*cardTask
	hidden, hk := permsIn(ctx).hiddenLibList(), hiddenKey(permsIn(ctx)) // Plex libraries hidden from them
	for _, h := range layout {
		if h.Hidden {
			continue
		}
		var t *cardTask
		switch h.ID {
		case "pick":
			t = s.cardStart(h.ID, nextFor, func(ctx context.Context) (any, error) { return s.pickCard(ctx, nextFor) })
		case "week":
			t = s.cardStart(h.ID, nextFor, func(ctx context.Context) (any, error) { return s.weekCard(ctx, nextFor, time.Now()) })
		case "foryou":
			t = s.cardStart(h.ID, nextFor, func(ctx context.Context) (any, error) { return s.forYouCard(ctx, nextFor) })
		case "ratings":
			t = s.cardStart(h.ID, user, func(ctx context.Context) (any, error) { return s.ratingsCard(ctx, user) })
		case "month":
			t = s.cardStart(h.ID, user+hk, func(ctx context.Context) (any, error) { return s.monthCard(ctx, user, time.Now(), hidden) })
		case "onthisday":
			day := time.Now().Format("01-02")
			t = s.cardStart(h.ID, user+"|"+day+hk, func(ctx context.Context) (any, error) { return s.onThisDayCard(ctx, user, time.Now(), hidden) })
		case "dropped":
			t = s.cardStart(h.ID, nextFor, func(ctx context.Context) (any, error) { return s.droppedCard(ctx, nextFor) })
		case "added":
			t = s.cardStart(h.ID, "", s.addedCard)
		}
		if t != nil {
			tasks = append(tasks, t)
		}
	}
	out := make(map[string]any, len(tasks))
	pending := map[string]bool{}
	lf := s.libFilterFor(ctx, permsIn(ctx)) // Plex libraries hidden from them
	deadline := time.Now().Add(homeWait)    // one wait shared by every cold card
	for _, t := range tasks {
		v, wait := t.wait(ctx, deadline)
		if p, ok := v.(*PickCard); ok && p != nil {
			v = p.shuffled()
		}
		switch {
		case wait:
			pending[t.id] = true
		case v != nil:
			out[t.id] = lf.card(v)
		}
		tm.mark("card-" + t.id)
	}
	return out, pending
}

type noCardsKey struct{}

// withoutCards marks a page built at startup (Warm): it leaves the optional
// cards alone, so they never add to the work done while the app starts.
func withoutCards(ctx context.Context) context.Context {
	return context.WithValue(ctx, noCardsKey{}, true)
}

// ---------- each card ----------

// pickPool is how many unwatched titles (chosen at random) a pick is drawn
// from, and pickShown how many the page carries for Another.
const (
	pickPool  = 40
	pickShown = 12
)

func (s *Server) pickCard(ctx context.Context, user string) (any, error) {
	all, err := s.st.WatchItems(ctx, 0, user)
	all = s.libFilterFor(ctx, permsIn(ctx)).watchItems(all)
	if err != nil {
		return nil, err
	}
	p := &PickCard{User: user}
	for _, it := range all {
		if it.Plays == 0 {
			p.Items = append(p.Items, PickItem{WatchItem: it})
		}
	}
	p.Total = len(p.Items)
	rand.Shuffle(len(p.Items), func(i, j int) { p.Items[i], p.Items[j] = p.Items[j], p.Items[i] })
	p.Items = p.Items[:min(len(p.Items), pickPool):min(len(p.Items), pickPool)]
	for i := range p.Items {
		if ctx.Err() == nil {
			p.Items[i].Poster = s.posterURL(p.Items[i].Kind, p.Items[i].Title+yearSuffix(p.Items[i].Year))
		}
	}
	return p, nil
}

// shuffled is a copy with a fresh random few, so each visit picks anew.
func (p *PickCard) shuffled() *PickCard {
	out := &PickCard{User: p.User, Total: p.Total, Items: make([]PickItem, len(p.Items))}
	copy(out.Items, p.Items)
	rand.Shuffle(len(out.Items), func(i, j int) { out.Items[i], out.Items[j] = out.Items[j], out.Items[i] })
	if len(out.Items) > pickShown {
		out.Items = out.Items[:pickShown]
	}
	return out
}

func (s *Server) weekCard(ctx context.Context, user string, now time.Time) (any, error) {
	from := dayStart(now)
	to := from.AddDate(0, 0, 7)
	cal := s.eng.Calendar(ctx, from, to)
	w := &WeekCard{User: user, NoArr: cal.NoArr, Problem: cal.Problem}
	mine := s.mineSet(ctx, user)
	days := map[string]*WeekDay{}
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		label := d.Format("Monday")
		switch {
		case d.Equal(from):
			label = "Today"
		case d.Equal(from.AddDate(0, 0, 1)):
			label = "Tomorrow"
		}
		w.Days = append(w.Days, WeekDay{Label: label, Date: d.Format("2006-01-02")})
	}
	for i := range w.Days {
		days[w.Days[i].Date] = &w.Days[i]
	}
	items := append([]core.ComingSoon(nil), cal.Items...)
	sort.SliceStable(items, func(i, j int) bool { return items[i].At < items[j].At })
	for _, it := range items {
		if !mine[strings.ToLower(it.Title)] {
			continue
		}
		ci := calItem{ComingSoon: it, Mine: true}
		if it.Kind == "episode" {
			ci.URL = showURL(it.Title, -1)
		} else {
			ci.URL = findURL("movie", it.Title)
		}
		if d := days[time.Unix(it.At, 0).Local().Format("2006-01-02")]; d != nil {
			d.Items = append(d.Items, ci)
		}
	}
	kept := w.Days[:0]
	for _, d := range w.Days {
		if len(d.Items) > 0 {
			kept = append(kept, d)
		}
	}
	w.Days = kept
	return w, nil
}

// forYouShown is how many recommendations the For you card shows.
const forYouShown = 5

func (s *Server) forYouCard(ctx context.Context, user string) (any, error) {
	list, err := s.eng.RecList(ctx, user)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Rating() > list[j].Rating() })
	f := &ForYouCard{User: user}
	for _, c := range list[:min(len(list), forYouShown)] {
		c.Because, c.Overview = nil, "" // the card shows titles only
		f.Items = append(f.Items, ForYouItem{Rec: c, Poster: s.posterURL(c.Kind, c.Title+yearSuffix(c.Year))})
	}
	return f, nil
}

// ratingsShown is how many ratings the Recent ratings card shows.
const ratingsShown = 8

func (s *Server) ratingsCard(ctx context.Context, user string) (any, error) {
	rows, err := s.st.DB.QueryContext(ctx, `SELECT r.media_id, m.kind, m.title, COALESCE(m.year,0), COALESCE(m.show_title,''),
		COALESCE(m.season,0), COALESCE(m.episode,0), r.user, r.rating, r.rated_at
		FROM ratings r JOIN media m ON m.id=r.media_id
		WHERE (?1='' OR r.user=?1) AND m.kind IN ('movie','episode') ORDER BY r.rated_at DESC LIMIT ?2`, user, ratingsShown)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	c := &RatingsCard{}
	for rows.Next() {
		var r RatedRow
		if err := rows.Scan(&r.MediaID, &r.Kind, &r.Title, &r.Year, &r.Show, &r.Season, &r.Episode, &r.User, &r.Rating, &r.At); err != nil {
			return nil, err
		}
		c.Items = append(c.Items, r)
	}
	return c, rows.Err()
}

func (s *Server) monthCard(ctx context.Context, user string, now time.Time, hidden []string) (any, error) {
	ids, err := s.st.HiddenMedia(ctx, hidden)
	if err != nil {
		return nil, err
	}
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	last := first.AddDate(0, -1, 0)
	// The same point last month, cut at last month's end (31 March → 28 Feb).
	same := last.Add(now.Sub(first))
	if same.After(first) {
		same = first
	}
	m := &MonthCard{Month: now.Format("January"), LastMonth: last.Format("January")}
	count := func(from, to time.Time) (int, int64, error) {
		var n int
		var sec int64
		err := s.st.DB.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(m.duration_s),0) FROM plays p JOIN media m ON m.id=p.media_id
			WHERE p.watched_at >= ?1 AND p.watched_at < ?2 AND m.kind IN ('movie','episode') AND (?3='' OR p.user=?3)
			AND p.media_id NOT IN (SELECT value FROM json_each(?4))`,
			from.Unix(), to.Unix(), user, ids).Scan(&n, &sec)
		return n, sec, err
	}
	if m.Plays, m.Seconds, err = count(first, now); err != nil {
		return nil, err
	}
	if m.LastPlays, m.LastSeconds, err = count(last, same); err != nil {
		return nil, err
	}
	if m.LastTotal, _, err = count(last, first); err != nil {
		return nil, err
	}
	return m, nil
}

// onThisDayYears is how far back On this day looks, and onThisDayShown how
// many titles each year lists.
const (
	onThisDayYears = 20
	onThisDayShown = 5
)

func (s *Server) onThisDayCard(ctx context.Context, user string, now time.Time, hidden []string) (any, error) {
	c := &OnThisDayCard{Date: now.Format("2 January")}
	ids, err := s.st.HiddenMedia(ctx, hidden)
	if err != nil {
		return nil, err
	}
	var oldest int64
	if err := s.st.DB.QueryRowContext(ctx, `SELECT COALESCE(MIN(watched_at),0) FROM plays WHERE (?1='' OR user=?1)`, user).Scan(&oldest); err != nil {
		return nil, err
	}
	if oldest == 0 {
		return c, nil
	}
	firstYear := time.Unix(oldest, 0).Local().Year()
	for ago := 1; ago <= onThisDayYears; ago++ {
		y := now.Year() - ago
		if y < firstYear {
			break
		}
		from := time.Date(y, now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
		if from.Month() != now.Month() { // 29 February in a year without one
			continue
		}
		rows, err := s.st.DB.QueryContext(ctx, `SELECT m.id, m.kind, m.title, COALESCE(m.year,0), COALESCE(m.show_title,''),
			COALESCE(m.season,0), COALESCE(m.episode,0), p.user, p.watched_at
			FROM plays p JOIN media m ON m.id=p.media_id
			WHERE p.watched_at >= ?1 AND p.watched_at < ?2 AND m.kind IN ('movie','episode') AND p.private=0 AND (?3='' OR p.user=?3)
			AND p.media_id NOT IN (SELECT value FROM json_each(?4))
			ORDER BY p.watched_at`, from.Unix(), from.AddDate(0, 0, 1).Unix(), user, ids)
		if err != nil {
			return nil, err
		}
		day := OnThisDay{Year: y, Ago: ago}
		for rows.Next() {
			var r RatedRow
			if err := rows.Scan(&r.MediaID, &r.Kind, &r.Title, &r.Year, &r.Show, &r.Season, &r.Episode, &r.User, &r.At); err != nil {
				rows.Close()
				return nil, err
			}
			if len(day.Plays) < onThisDayShown {
				day.Plays = append(day.Plays, r)
			} else {
				day.More++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(day.Plays) > 0 {
			c.Years = append(c.Years, day)
		}
	}
	return c, nil
}

func (s *Server) droppedCard(ctx context.Context, user string) (any, error) {
	d := &DroppedCard{User: user}
	if user == "" {
		return d, nil
	}
	list, err := s.st.DroppedShows(ctx, user)
	if err != nil {
		return nil, err
	}
	d.Count = len(list)
	for _, x := range list[:min(len(list), 5)] {
		d.Titles = append(d.Titles, x.Title)
	}
	return d, nil
}

// addedLook is how many of the newest archive rows Library additions reads,
// and addedShown how many titles it shows.
const (
	addedLook  = 300
	addedShown = 8
)

// addedCard reads the newest rows of the Plex archive (new items get new
// ids, so the newest are at the end) and lists them by when Plex added them,
// a show's new episodes together. Private libraries are left out.
func (s *Server) addedCard(ctx context.Context) (any, error) {
	rows, err := s.st.DB.QueryContext(ctx, `SELECT type, COALESCE(title,''), COALESCE(grandparent_title,''), COALESCE(year,0),
		COALESCE(added_at,0), COALESCE(section_title,'')
		FROM plex_items WHERE type IN ('movie','show','episode') AND deleted_at IS NULL ORDER BY id DESC LIMIT ?1`, addedLook)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	private := map[string]bool{}
	for _, l := range s.cfg.PrivateLibraries {
		private[strings.ToLower(l)] = true
	}
	byShow := map[string]*AddedRow{}
	var list []*AddedRow
	for rows.Next() {
		var typ, title, show, section string
		var year int
		var at int64
		if err := rows.Scan(&typ, &title, &show, &year, &at, &section); err != nil {
			return nil, err
		}
		if private[strings.ToLower(section)] || at == 0 {
			continue
		}
		switch typ {
		case "movie":
			list = append(list, &AddedRow{Kind: "movie", Title: title, Year: year, AddedAt: at})
		case "show", "episode":
			name := title
			if typ == "episode" {
				name = show
			}
			if name == "" {
				continue
			}
			r := byShow[strings.ToLower(name)]
			if r == nil {
				r = &AddedRow{Kind: "show", Title: name}
				if typ == "show" {
					r.Year = year
				}
				byShow[strings.ToLower(name)] = r
				list = append(list, r)
			}
			if typ == "episode" {
				r.Episodes++
			}
			r.AddedAt = max(r.AddedAt, at)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].AddedAt > list[j].AddedAt })
	c := &AddedCard{}
	for _, r := range list[:min(len(list), addedShown)] {
		name := r.Title
		if r.Kind == "movie" {
			name += yearSuffix(r.Year)
		}
		r.Poster = s.posterURL(r.Kind, name)
		c.Items = append(c.Items, *r)
	}
	return c, nil
}
