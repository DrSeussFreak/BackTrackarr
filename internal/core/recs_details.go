package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Each recommendation carries its plot and public ratings: TMDB's always
// (TMDB_API_KEY), and IMDb's and Rotten Tomatoes' when an OMDb key is set
// (OMDB_API_KEY). Lookups are kept in the kv table for a month.

type titleDetails struct {
	IMDB     string   `json:"imdb,omitempty"`
	TVDB     int      `json:"tvdb,omitempty"`
	Overview string   `json:"overview,omitempty"`
	Rating   float64  `json:"rating,omitempty"`
	Votes    int      `json:"votes,omitempty"`
	Titles   []string `json:"titles,omitempty"` // its title and original title
	Year     int      `json:"year,omitempty"`
}

// matches reports whether TMDB's entry is the recommended title: same name
// (or original name) and, when both are known, a year at most one apart.
func (d *titleDetails) matches(title string, year int) bool {
	want := store.NormTitle(title)
	for _, t := range d.Titles {
		if store.NormTitle(t) == want {
			return year == 0 || d.Year == 0 || abs(d.Year-year) <= 1
		}
	}
	return false
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func (e *Engine) tmdbDetails(ctx context.Context, kind string, id int) (*titleDetails, error) {
	typ := "movie"
	if kind == "show" {
		typ = "tv"
	}
	key := fmt.Sprintf("details2|%s|%d|%s", typ, id, time.Now().Format("2006-01"))
	if v, _ := e.st.GetKV(ctx, key); v != "" {
		var d titleDetails
		if json.Unmarshal([]byte(v), &d) == nil {
			return &d, nil
		}
	}
	var res struct {
		IMDB     string  `json:"imdb_id"`
		Overview string  `json:"overview"`
		Rating   float64 `json:"vote_average"`
		Votes    int     `json:"vote_count"`
		Title    string  `json:"title"`
		Name     string  `json:"name"`
		OrigT    string  `json:"original_title"`
		OrigN    string  `json:"original_name"`
		Released string  `json:"release_date"`
		FirstAir string  `json:"first_air_date"`
		External struct {
			IMDB string `json:"imdb_id"`
			TVDB int    `json:"tvdb_id"`
		} `json:"external_ids"`
	}
	if err := e.tmdb(ctx, fmt.Sprintf("/%s/%d", typ, id), url.Values{"append_to_response": {"external_ids"}}, &res); err != nil {
		return nil, err
	}
	d := &titleDetails{IMDB: res.IMDB, TVDB: res.External.TVDB, Overview: strings.TrimSpace(res.Overview), Rating: res.Rating, Votes: res.Votes,
		Year: yearOf(res.Released + res.FirstAir)}
	for _, t := range []string{res.Title, res.Name, res.OrigT, res.OrigN} {
		if t = strings.TrimSpace(t); t != "" {
			d.Titles = append(d.Titles, t)
		}
	}
	if d.IMDB == "" {
		d.IMDB = res.External.IMDB
	}
	b, _ := json.Marshal(d)
	_ = e.st.SetKV(ctx, key, string(b))
	return d, nil
}

type omdbRatings struct {
	Rating float64 `json:"rating,omitempty"`
	Votes  int     `json:"votes,omitempty"`
	RT     string  `json:"rt,omitempty"`
	Plot   string  `json:"plot,omitempty"`
}

// omdb reads IMDb's and Rotten Tomatoes' ratings for an IMDb id.
func (e *Engine) omdb(ctx context.Context, imdb string) (*omdbRatings, error) {
	if e.cfg.OMDBKey == "" || !strings.HasPrefix(imdb, "tt") {
		return nil, nil
	}
	key := fmt.Sprintf("omdb|%s|%s", imdb, time.Now().Format("2006-01"))
	if v, _ := e.st.GetKV(ctx, key); v != "" {
		var o omdbRatings
		if json.Unmarshal([]byte(v), &o) == nil {
			return &o, nil
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.cfg.OMDBURL+"/?"+url.Values{"i": {imdb}, "apikey": {e.cfg.OMDBKey}}.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := tmdbHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("omdb: request failed") // the address holds the key: never pass the raw error on
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("omdb: %s", resp.Status)
	}
	var res struct {
		Response string `json:"Response"`
		Rating   string `json:"imdbRating"`
		Votes    string `json:"imdbVotes"`
		Plot     string `json:"Plot"`
		Ratings  []struct {
			Source string `json:"Source"`
			Value  string `json:"Value"`
		} `json:"Ratings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, err
	}
	o := &omdbRatings{}
	if res.Response == "True" {
		o.Rating, _ = strconv.ParseFloat(res.Rating, 64)
		o.Votes, _ = strconv.Atoi(strings.ReplaceAll(res.Votes, ",", ""))
		if res.Plot != "N/A" {
			o.Plot = res.Plot
		}
		for _, r := range res.Ratings {
			if r.Source == "Rotten Tomatoes" {
				o.RT = r.Value
			}
		}
	}
	b, _ := json.Marshal(o)
	_ = e.st.SetKV(ctx, key, string(b))
	return o, nil
}

// fillRecDetails finds a recommendation's ids, where it streams, its plot
// and its ratings. Detailed is set once the lookups went through, so a title
// that failed (TMDB down) is tried again later.
func (e *Engine) fillRecDetails(ctx context.Context, rec *store.Rec) {
	if e.cfg.TMDBKey == "" {
		return
	}
	var d *titleDetails
	if rec.TMDB != 0 {
		// An id the service remembered can belong to another title: keep it
		// only when TMDB's entry has the same name and year.
		got, err := e.tmdbDetails(ctx, rec.Kind, rec.TMDB)
		if err != nil {
			return
		}
		if got.matches(rec.Title, rec.Year) {
			d = got
		} else {
			rec.TMDB, rec.TVDB, rec.IMDB, rec.Providers = 0, 0, "", nil
		}
	}
	if rec.TMDB == 0 {
		h, err := e.lookup(ctx, rec.Kind, rec.Title, rec.Year)
		if err != nil {
			return
		}
		if h == nil { // TMDB doesn't know it: nothing more to find
			rec.Detailed = true
			return
		}
		rec.TMDB = h.IDs.TMDB
		if rec.IMDB == "" {
			rec.IMDB = h.IDs.IMDB
		}
		if rec.TVDB == 0 {
			rec.TVDB = h.IDs.TVDB
		}
	}
	if len(rec.Providers) == 0 {
		rec.Providers, _ = e.WatchProviders(ctx, rec.Kind, rec.TMDB)
	}
	if d == nil {
		var err error
		if d, err = e.tmdbDetails(ctx, rec.Kind, rec.TMDB); err != nil {
			return
		}
	}
	rec.Overview, rec.TMDBRating, rec.TMDBVotes = d.Overview, d.Rating, d.Votes
	if d.IMDB != "" {
		rec.IMDB = d.IMDB // TMDB's id is more reliable than the one a model remembered
	}
	if rec.TVDB == 0 {
		rec.TVDB = d.TVDB
	}
	if o, err := e.omdb(ctx, rec.IMDB); err != nil {
		return
	} else if o != nil {
		rec.IMDBRating, rec.IMDBVotes, rec.RT = o.Rating, o.Votes, o.RT
		if rec.Overview == "" {
			rec.Overview = o.Plot
		}
	}
	rec.Detailed = true
}

var trailingYear = regexp.MustCompile(`\s*\((19|20)\d\d\)\s*$`)

// recWhy turns the titles a service says led to a pick into links: each is
// matched to the viewer's own plays to find its IMDb page.
func (e *Engine) recWhy(ctx context.Context, titles []any, known map[string]string) []store.RecWhy {
	var out []store.RecWhy
	for _, v := range titles {
		t, _ := v.(string)
		t = strings.TrimSpace(trailingYear.ReplaceAllString(t, ""))
		if t == "" || len(out) >= 3 {
			continue
		}
		id, ok := known[t]
		if !ok {
			id = e.st.TitleIMDB(ctx, t)
			if known != nil {
				known[t] = id
			}
		}
		out = append(out, store.RecWhy{Title: t, IMDB: id})
	}
	return out
}

// FillMissingRecDetails looks up the plot and ratings of recommendations
// that don't have them yet, such as ones made before those were shown.
const recRecheckKey = "recdetails_recheck_v1"

func (e *Engine) FillMissingRecDetails(ctx context.Context) int {
	if e.cfg.TMDBKey == "" {
		return 0
	}
	if v, _ := e.st.GetKV(ctx, recRecheckKey); v == "" {
		// Details saved before ids were checked may belong to another title.
		if e.st.ClearRecDetails(ctx) == nil {
			_ = e.st.SetKV(ctx, recRecheckKey, strconv.FormatInt(time.Now().Unix(), 10))
		}
	}
	list, err := e.st.RecsMissingDetails(ctx, 2000)
	if err != nil {
		return 0
	}
	done := 0
	for i := range list {
		if ctx.Err() != nil {
			break
		}
		c := &list[i]
		e.fillRecDetails(ctx, c)
		if !c.Detailed {
			continue
		}
		if e.st.SetRecDetails(ctx, c) == nil {
			done++
		}
	}
	return done
}

// RecList is a person's running list, without what they've set aside or
// have watched since it was suggested.
func (e *Engine) RecList(ctx context.Context, user string) ([]store.Rec, error) {
	list, err := e.st.RecList(ctx, user)
	if err != nil {
		return nil, err
	}
	ignored, err := e.st.IgnoredSet(ctx, user)
	if err != nil {
		return nil, err
	}
	seen, err := e.st.SeenSetNow(ctx, user)
	if err != nil {
		return nil, err
	}
	out := list[:0]
	for _, c := range list {
		key := c.Kind + "|" + store.NormTitle(c.Title) + "|"
		if ignored[store.RecKey(c.Kind, c.Title)] || seen[key+strconv.Itoa(c.Year)] || (c.Kind == "show" && seen[key]) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// ---------- which instance a title goes to ----------

const arrDefaultKey = "arr_default|" // + movie | show

// arrTakes reports whether an instance of this kind can hold a movie or show.
func arrTakes(instKind, recKind string) bool {
	switch instKind {
	case "radarr":
		return recKind == "movie"
	case "sonarr":
		return recKind == "show"
	case "whisparr":
		return true // v2 holds scenes as series, v3 as movies
	}
	return false
}

// ArrFor lists the instances a movie or show can be added to, the default
// one first.
func (e *Engine) ArrFor(ctx context.Context, recKind string) []string {
	def := e.ArrDefault(ctx, recKind)
	var out []string
	for _, a := range e.cfg.Arr {
		if !arrTakes(a.Kind, recKind) {
			continue
		}
		if a.Name == def {
			out = append([]string{a.Name}, out...)
		} else {
			out = append(out, a.Name)
		}
	}
	return out
}

// ArrDefault is the instance movies or shows go to unless another is picked:
// the saved choice, else the first Radarr or Sonarr.
func (e *Engine) ArrDefault(ctx context.Context, recKind string) string {
	saved, _ := e.st.GetKV(ctx, arrDefaultKey+recKind)
	first := ""
	for _, a := range e.cfg.Arr {
		if !arrTakes(a.Kind, recKind) {
			continue
		}
		if a.Name == saved {
			return saved
		}
		if first == "" && a.Kind != "whisparr" {
			first = a.Name
		}
	}
	return first
}

// SetArrDefault saves where movies or shows go by default.
func (e *Engine) SetArrDefault(ctx context.Context, recKind, instance string) error {
	if recKind != "movie" && recKind != "show" {
		return fmt.Errorf("unknown kind %q", recKind)
	}
	for _, a := range e.cfg.Arr {
		if a.Name == instance && arrTakes(a.Kind, recKind) {
			return e.st.SetKV(ctx, arrDefaultKey+recKind, instance)
		}
	}
	return fmt.Errorf("%q can't hold %ss", instance, recKind)
}

// AddRecsToArr adds several recommendations at once: movies to one instance,
// shows to another. It returns one plain summary.
func (e *Engine) AddRecsToArr(ctx context.Context, ids []int64, movieTo, showTo string, report func(string)) (string, error) {
	added, already, failed := 0, 0, 0
	var problems []string
	for i, id := range ids {
		if ctx.Err() != nil {
			break
		}
		rec, err := e.st.GetRec(ctx, id)
		if err != nil || rec == nil {
			failed++
			continue
		}
		to := movieTo
		if rec.Kind == "show" {
			to = showTo
		}
		if to == "" {
			failed++
			problems = append(problems, fmt.Sprintf("%s: no instance chosen for %ss", rec.Title, rec.Kind))
			continue
		}
		report(fmt.Sprintf("adding %d of %d: %s", i+1, len(ids), rec.Title))
		msg, err := e.AddToArr(ctx, id, to)
		switch {
		case err != nil:
			failed++
			problems = append(problems, rec.Title+": "+err.Error())
		case strings.Contains(msg, "already in"):
			already++
		default:
			added++
		}
	}
	sum := fmt.Sprintf("%d added", added)
	if already > 0 {
		sum += fmt.Sprintf(", %d already there", already)
	}
	if failed > 0 {
		sum += fmt.Sprintf(", %d couldn't be added", failed)
		if len(problems) > 5 {
			problems = append(problems[:5], fmt.Sprintf("and %d more", len(problems)-5))
		}
		return sum, fmt.Errorf("%s (%s)", sum, strings.Join(problems, "; "))
	}
	return sum, nil
}
