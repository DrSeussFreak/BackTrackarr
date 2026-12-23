package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// More on title pages: where else to read about a title, who is in it, and
// where your own copy is (Plex, Sonarr, Radarr). Links are built for each
// page; nothing here changes anything anywhere.

// CastMember is someone in the cast.
type CastMember struct {
	Name  string `json:"name"`
	Role  string `json:"role,omitempty"`
	Photo string `json:"photo,omitempty"` // an address on this site
}

// Link opens a title somewhere else.
type Link struct {
	Name string
	URL  string
}

// LibraryEntry is one place that has (or wants) a title.
type LibraryEntry struct {
	Where string // "Plex", or a Sonarr/Radarr instance's name
	Note  string // "35 of 40 episodes · 120 GB", "Not downloaded yet"...
	URL   string // opens it there, "" when there is no address for it
	// For a Sonarr or Radarr entry: which title it is there, so the page
	// can offer its auto-delete choice. Kind is series or movie.
	ArrID int64
	Kind  string
}

// TitleDelete is a title's auto-delete choice, for its own page: one rule
// for each Sonarr or Radarr that has it.
type TitleDelete struct {
	On          bool              `json:"on"`           // the master switch
	People      []string          `json:"people"`       // who can be chosen
	DefaultWait int               `json:"default_wait"` // minutes, for a title with no rule yet
	Rules       []TitleDeleteRule `json:"rules"`
}

// TitleDeleteRule is one Sonarr or Radarr copy's rule.
type TitleDeleteRule struct {
	Instance    string   `json:"instance"`
	ArrID       int64    `json:"arr_id"`
	Kind        string   `json:"kind"` // series or movie
	Enabled     bool     `json:"enabled"`
	WholeSeries bool     `json:"whole_series"` // shows only
	Users       []string `json:"users"`
	WaitMinutes int      `json:"wait_minutes"`
	KeepLast    int      `json:"keep_last"` // shows only: the newest episodes always kept
}

// Has reports whether this person is one of the rule's people.
func (r TitleDeleteRule) Has(name string) bool {
	for _, u := range r.Users {
		if strings.EqualFold(u, name) {
			return true
		}
	}
	return false
}

// TitleDelete reads the auto-delete choice of a title from the Sonarr and
// Radarr entries its page already found. Nil when none has it.
func (e *Engine) TitleDelete(ctx context.Context, info TitleInfo) *TitleDelete {
	var out *TitleDelete
	for _, l := range info.Library {
		if l.ArrID == 0 || l.Kind == "" {
			continue
		}
		r, err := e.st.DeleteRuleOf(ctx, l.Where, l.ArrID)
		if err != nil {
			continue
		}
		if out == nil {
			opts := e.AutoDeleteOptions(ctx)
			out = &TitleDelete{On: e.AutoDeleteOn(ctx), People: []string{}, DefaultWait: opts.NewWaitMinutes()}
			if users, err := e.VisibleUsers(ctx); err == nil {
				for _, u := range users {
					out.People = append(out.People, u.Name)
				}
			}
		}
		if r.Users == nil {
			r.Users = []string{}
		}
		// Someone already chosen stays choosable, even if hidden from lists.
		for _, u := range r.Users {
			if !slices.ContainsFunc(out.People, func(p string) bool { return strings.EqualFold(p, u) }) {
				out.People = append(out.People, u)
			}
		}
		if !r.Enabled && !r.WholeSeries && len(r.Users) == 0 {
			r.GraceMinutes = out.DefaultWait // no rule yet: it would start with the usual wait
		}
		out.Rules = append(out.Rules, TitleDeleteRule{Instance: r.Instance, ArrID: r.ArrID, Kind: r.Kind, Enabled: r.Enabled,
			WholeSeries: r.WholeSeries, Users: r.Users, WaitMinutes: r.GraceMinutes, KeepLast: r.KeepLast})
	}
	return out
}

// tmdbExtras copies the details beyond the summary.
func tmdbExtras(info *TitleInfo, typ string, id int, d tmdbInfo) {
	info.IDs = model.IDs{TMDB: id, IMDB: d.IMDB, TVDB: d.External.TVDB}
	if info.IDs.IMDB == "" {
		info.IDs.IMDB = d.External.IMDB
	}
	var directors []string
	for _, c := range d.Credits.Crew {
		if c.Job == "Director" && len(directors) < 3 {
			directors = append(directors, c.Name)
		}
	}
	if len(directors) > 0 {
		info.Crew = append(info.Crew, "Directed by "+strings.Join(directors, ", "))
	}
	var creators []string
	for _, c := range d.CreatedBy {
		if len(creators) < 3 {
			creators = append(creators, c.Name)
		}
	}
	if len(creators) > 0 {
		info.Crew = append(info.Crew, "Created by "+strings.Join(creators, ", "))
	}
	if len(d.Networks) > 0 {
		info.Network = d.Networks[0].Name
	}
	info.Status, info.Score, info.Votes, info.Homepage = d.Status, d.Score, d.Votes, d.Homepage
	if typ == "tv" {
		info.Seasons, info.Episodes = d.Seasons, d.Episodes
		if d.NextEp != nil {
			info.NextAir, info.NextName = d.NextEp.AirDate, d.NextEp.Name
		}
	}
	best := -1
	for _, v := range d.Videos.Results {
		if v.Site != "YouTube" || v.Key == "" {
			continue
		}
		rank := 0
		if v.Type == "Trailer" {
			rank += 2
		}
		if v.Official {
			rank++
		}
		if rank > best {
			best, info.Trailer = rank, "https://www.youtube.com/watch?v="+url.QueryEscape(v.Key)
		}
	}
}

// addExtras copies TMDB's extra details into what Plex described.
func (t TitleInfo) addExtras(o TitleInfo) TitleInfo {
	if len(o.People) > 0 {
		t.People = o.People
	}
	t.Crew, t.Network, t.Status = o.Crew, o.Network, o.Status
	t.Seasons, t.Episodes, t.NextAir, t.NextName = o.Seasons, o.Episodes, o.NextAir, o.NextName
	t.Score, t.Votes, t.Trailer, t.Homepage = o.Score, o.Votes, o.Trailer, o.Homepage
	t.IDs.Merge(o.IDs)
	if t.Studio == "" {
		t.Studio = o.Studio
	}
	if t.From == "Plex" && o.From == "TMDB" {
		t.From = "Plex and TMDB"
	}
	return t
}

// plexIDs reads the IMDb, TMDB and TVDB ids Plex keeps for an item.
func plexIDs(raw []byte) model.IDs {
	var d struct {
		Guid []struct {
			ID string `json:"id"`
		} `json:"Guid"`
	}
	var ids model.IDs
	if json.Unmarshal(raw, &d) != nil {
		return ids
	}
	for _, g := range d.Guid {
		scheme, val, ok := strings.Cut(g.ID, "://")
		if !ok {
			continue
		}
		switch scheme {
		case "imdb":
			if ids.IMDB == "" && strings.HasPrefix(val, "tt") {
				ids.IMDB = val
			}
		case "tmdb":
			if n, err := strconv.Atoi(val); err == nil && ids.TMDB == 0 {
				ids.TMDB = n
			}
		case "tvdb":
			if n, err := strconv.Atoi(val); err == nil && ids.TVDB == 0 {
				ids.TVDB = n
			}
		}
	}
	return ids
}

// webLinks lists the sites that have a page for a movie ("movie") or show
// ("tv").
func webLinks(typ string, ids model.IDs, homepage string) []Link {
	var out []Link
	if ids.IMDB != "" {
		out = append(out, Link{"IMDb", "https://www.imdb.com/title/" + url.PathEscape(ids.IMDB) + "/"})
	}
	if ids.TMDB != 0 {
		out = append(out, Link{"TMDB", fmt.Sprintf("https://www.themoviedb.org/%s/%d", typ, ids.TMDB)})
	}
	if typ == "tv" && ids.TVDB != 0 {
		out = append(out, Link{"TVDB", fmt.Sprintf("https://thetvdb.com/dereferrer/series/%d", ids.TVDB)})
	}
	if ids.TMDB != 0 {
		kind := "movie"
		if typ == "tv" {
			kind = "show"
		}
		out = append(out, Link{"Trakt", fmt.Sprintf("https://trakt.tv/search/tmdb/%d?id_type=%s", ids.TMDB, kind)})
		if typ == "movie" {
			out = append(out, Link{"Letterboxd", fmt.Sprintf("https://letterboxd.com/tmdb/%d/", ids.TMDB)})
		}
	}
	if strings.HasPrefix(homepage, "https://") || strings.HasPrefix(homepage, "http://") {
		out = append(out, Link{"Official site", homepage})
	}
	return out
}

// plexLink opens an item in Plex's web app.
func (e *Engine) plexLink(ctx context.Context, ratingKey string) string {
	if ratingKey == "" || e.plex == nil {
		return ""
	}
	machine, err := e.MachineID(ctx)
	if err != nil || machine == "" {
		return ""
	}
	return "https://app.plex.tv/desktop/#!/server/" + url.PathEscape(machine) +
		"/details?key=" + url.QueryEscape("/library/metadata/"+ratingKey)
}

// arrFind finds a title in Sonarr or Radarr and fills in ids it knows.
func (e *Engine) arrFind(ctx context.Context, kind, title string, year int, ids *model.IDs) []store.ArrRecord {
	recs, _ := e.st.ArrFind(ctx, kind, title, year, ids.TVDB, ids.TMDB, ids.IMDB)
	for _, r := range recs {
		ids.Merge(model.IDs{TVDB: r.TVDB, TMDB: r.TMDB, IMDB: r.IMDB})
	}
	return recs
}

type arrNote struct {
	at   time.Time
	note string
	miss bool // the instance didn't answer
}

func (n arrNote) keep() time.Duration {
	if n.miss {
		return arrMissFor
	}
	return arrNoteFor
}

var arrNotes sync.Map // instance|id -> arrNote

const arrNoteFor = 10 * time.Minute

// arrEntry says how a series or movie stands in one instance. Episode
// counts and sizes aren't kept, so they are asked for (briefly cached).
func (e *Engine) arrEntry(ctx context.Context, kind string, r store.ArrRecord) LibraryEntry {
	ent := LibraryEntry{Where: r.Instance, ArrID: r.ArrID, Kind: kind}
	var inst *arrClient
	for _, in := range e.cfg.Arr {
		if in.Name == r.Instance {
			inst = &arrClient{inst: in}
			break
		}
	}
	var saved struct {
		Slug string `json:"titleSlug"`
	}
	_ = json.Unmarshal(r.Raw, &saved)
	if inst != nil && inst.inst.LinkURL != "" {
		switch {
		case kind == "series" && saved.Slug != "":
			ent.URL = inst.inst.LinkURL + "/series/" + url.PathEscape(saved.Slug)
		case kind == "movie" && r.TMDB != 0:
			ent.URL = inst.inst.LinkURL + "/movie/" + strconv.Itoa(r.TMDB)
		}
	}
	monitored := "Not monitored"
	if r.Monitored {
		monitored = "Monitored"
	}
	key := fmt.Sprintf("%s|%d", r.Instance, r.ArrID)
	if v, ok := arrNotes.Load(key); ok && time.Since(v.(arrNote).at) < v.(arrNote).keep() {
		ent.Note = v.(arrNote).note
		return ent
	}
	ent.Note = monitored
	if inst == nil {
		return ent
	}
	if note := budgeted(ctx, pageBudget, func(ctx context.Context) string {
		note, ok := inst.arrStatus(ctx, kind, r.ArrID, monitored)
		if !ok {
			// No answer: the plain note is kept for an hour rather than
			// asked for again on every load.
			arrNotes.Store(key, arrNote{at: time.Now(), note: monitored, miss: true})
			return ""
		}
		arrNotes.Store(key, arrNote{at: time.Now(), note: note})
		return note
	}); note != "" {
		ent.Note = note
	}
	return ent
}

// arrStatus asks an instance how a series or movie stands: episodes and
// size, or whether the movie is downloaded. ok is false when it didn't
// answer.
func (inst *arrClient) arrStatus(ctx context.Context, kind string, id int64, monitored string) (string, bool) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if kind == "series" {
		var d struct {
			Status string `json:"status"`
			Stats  struct {
				Files int   `json:"episodeFileCount"`
				Count int   `json:"episodeCount"`
				Size  int64 `json:"sizeOnDisk"`
			} `json:"statistics"`
		}
		if inst.do(cctx, "GET", "/series/"+strconv.FormatInt(id, 10), nil, nil, &d) != nil {
			return "", false
		}
		parts := []string{monitored}
		if d.Stats.Count > 0 {
			parts = append(parts, fmt.Sprintf("%d of %d episodes", d.Stats.Files, d.Stats.Count))
		}
		if d.Stats.Size > 0 {
			parts = append(parts, sizeText(d.Stats.Size))
		}
		return strings.Join(parts, " · "), true
	}
	var d struct {
		HasFile bool  `json:"hasFile"`
		Size    int64 `json:"sizeOnDisk"`
	}
	if inst.do(cctx, "GET", "/movie/"+strconv.FormatInt(id, 10), nil, nil, &d) != nil {
		return "", false
	}
	if !d.HasFile {
		return monitored + " · Not downloaded yet", true
	}
	note := monitored + " · Downloaded"
	if d.Size > 0 {
		note += " · " + sizeText(d.Size)
	}
	return note, true
}

func sizeText(b int64) string {
	switch {
	case b >= 1<<40:
		return fmt.Sprintf("%.1f TB", float64(b)/(1<<40))
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	default:
		return fmt.Sprintf("%d MB", b>>20)
	}
}

// library lists Plex (when it has the title) and each Sonarr/Radarr
// instance that has it.
func (e *Engine) library(ctx context.Context, plexHit *store.PlexEntry, kind string, recs []store.ArrRecord) []LibraryEntry {
	var out []LibraryEntry
	if plexHit != nil {
		ent := LibraryEntry{Where: "Plex", Note: plexHit.Section, URL: e.plexLink(ctx, plexHit.RatingKey)}
		out = append(out, ent)
	}
	// Each instance is asked at the same time, so a page waits for the
	// slowest one rather than for all of them in turn.
	ents := make([]LibraryEntry, len(recs))
	var wg sync.WaitGroup
	for i, r := range recs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ents[i] = e.arrEntry(ctx, kind, r)
		}()
	}
	wg.Wait()
	return append(out, ents...)
}

// tmdbFind finds a title's TMDB id from its IMDb or TVDB id, which Plex and
// Sonarr/Radarr know for sure; a search by name can pick another title with
// the same name. Kept for good once found.
func (e *Engine) tmdbFind(ctx context.Context, typ string, ids model.IDs) int {
	if e.cfg.TMDBKey == "" {
		return 0
	}
	try := []struct{ source, id string }{}
	if ids.IMDB != "" {
		try = append(try, struct{ source, id string }{"imdb_id", ids.IMDB})
	}
	if ids.TVDB != 0 {
		try = append(try, struct{ source, id string }{"tvdb_id", strconv.Itoa(ids.TVDB)})
	}
	for _, t := range try {
		key := "tmdbfind|" + typ + "|" + t.source + "|" + t.id
		if v, _ := e.st.GetKV(ctx, key); v != "" {
			if n, _ := strconv.Atoi(v); n > 0 {
				return n
			}
			continue // known to have no match
		}
		var d struct {
			Movies []struct {
				ID int `json:"id"`
			} `json:"movie_results"`
			Shows []struct {
				ID int `json:"id"`
			} `json:"tv_results"`
		}
		if err := e.tmdb(ctx, "/find/"+url.PathEscape(t.id), url.Values{"external_source": {t.source}}, &d); err != nil {
			continue
		}
		id := 0
		if typ == "movie" && len(d.Movies) > 0 {
			id = d.Movies[0].ID
		}
		if typ == "tv" && len(d.Shows) > 0 {
			id = d.Shows[0].ID
		}
		_ = e.st.SetKV(ctx, key, strconv.Itoa(max(id, -1)))
		if id > 0 {
			return id
		}
	}
	return 0
}
