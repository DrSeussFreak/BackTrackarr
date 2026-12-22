package core

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// A request can name a title by a link instead of its name: an IMDb, TMDB
// or TVDB page, their short addresses, or a bare IMDb id (tt0113277).
// TitleFromLink turns it into "Heat (1995)".

// linkSites are the only hosts a link is read from, or followed to.
var linkSites = map[string]string{
	"imdb.com": "imdb", "www.imdb.com": "imdb", "m.imdb.com": "imdb", "imdb.to": "imdb",
	"themoviedb.org": "tmdb", "www.themoviedb.org": "tmdb", "tmdb.org": "tmdb", "www.tmdb.org": "tmdb",
	"thetvdb.com": "tvdb", "www.thetvdb.com": "tvdb", "tvdb.com": "tvdb", "www.tvdb.com": "tvdb",
}

var (
	linkRe     = regexp.MustCompile(`(?i)(?:https?://)?(?:[a-z0-9-]+\.)*(?:imdb\.com|imdb\.to|themoviedb\.org|tmdb\.org|thetvdb\.com|tvdb\.com)(?:[/?][^\s]*)?`)
	imdbIDRe   = regexp.MustCompile(`\btt\d{6,10}\b`)
	bareIMDBRe = regexp.MustCompile(`^tt\d{6,10}$`)
	tmdbPathRe = regexp.MustCompile(`^/(movie|tv)/(\d+)(?:-([^/]+))?`)
	tvdbRefRe  = regexp.MustCompile(`^/dereferrer/(series|movie|movies)/(\d+)`)
	tvdbSlugRe = regexp.MustCompile(`^/(series|movies)/([^/]+)`)
)

// linkedRef is what a link points at.
type linkedRef struct {
	site string // imdb | tmdb | tvdb
	id   string // that site's id; "" when the link only has a name in it
	kind string // movie | tv | "" (not known from the link)
	name string // a name read from the address, for when the lookup can't run
}

// linkClient follows a short link without ever leaving linkSites.
var linkClient = &http.Client{
	Timeout:       6 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// findLink picks the first IMDb, TMDB or TVDB address (or bare IMDb id) out of text.
func findLink(text string) (*url.URL, string) {
	text = strings.TrimSpace(text)
	if bareIMDBRe.MatchString(text) {
		u, _ := url.Parse("https://www.imdb.com/title/" + text + "/")
		return u, text
	}
	at := linkRe.FindStringIndex(text)
	if at == nil {
		return nil, ""
	}
	// The whole host has to be one of ours: not notimdb.com, not imdb.com.example.com.
	if (at[0] > 0 && hostChar(text[at[0]-1])) || (at[1] < len(text) && hostChar(text[at[1]])) {
		return nil, ""
	}
	raw := strings.TrimRight(text[at[0]:at[1]], ".,;)")
	full := raw
	if !strings.Contains(full, "://") {
		full = "https://" + full
	}
	u, err := url.Parse(full)
	if err != nil || linkSites[strings.ToLower(u.Hostname())] == "" {
		return nil, ""
	}
	return u, raw
}

func hostChar(c byte) bool {
	return c == '.' || c == '-' || c == '/' || c == ':' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// readLink reads what an address on one of linkSites points at; ok is false
// when it names nothing (a short link that has to be followed first).
func readLink(u *url.URL) (linkedRef, bool) {
	l := linkedRef{site: linkSites[strings.ToLower(u.Hostname())]}
	switch l.site {
	case "imdb":
		if l.id = imdbIDRe.FindString(u.Path); l.id != "" {
			return l, true
		}
	case "tmdb":
		if m := tmdbPathRe.FindStringSubmatch(u.Path); m != nil {
			l.kind, l.id, l.name = m[1], m[2], slugName(m[3])
			return l, true
		}
	case "tvdb":
		if m := tvdbRefRe.FindStringSubmatch(u.Path); m != nil {
			l.id, l.kind = m[2], map[string]string{"series": "tv"}[m[1]]
			if l.kind == "" {
				l.kind = "movie"
			}
			return l, true
		}
		if id := u.Query().Get("id"); id != "" && strings.Trim(id, "0123456789") == "" {
			l.id = id
			if tab := u.Query().Get("tab"); tab == "series" || tab == "" {
				l.kind = "tv"
			} else {
				l.kind = "movie"
			}
			return l, true
		}
		if m := tvdbSlugRe.FindStringSubmatch(u.Path); m != nil {
			l.kind, l.name = map[string]string{"series": "tv", "movies": "movie"}[m[1]], slugName(m[2])
			return l, l.name != ""
		}
	}
	return l, false
}

// slugName makes "the-west-wing" read "The West Wing".
func slugName(slug string) string {
	words := strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(slug))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// followLink asks a short address where it leads, a few hops at most and
// only between the sites above, so a request can't make the server fetch
// anything else.
func followLink(ctx context.Context, u *url.URL) (linkedRef, bool) {
	for hop := 0; hop < 4; hop++ {
		if l, ok := readLink(u); ok {
			return l, true
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return linkedRef{}, false
		}
		res, err := linkClient.Do(req)
		if err != nil {
			return linkedRef{}, false
		}
		res.Body.Close()
		next, err := res.Location()
		if err != nil || linkSites[strings.ToLower(next.Hostname())] == "" || next.Scheme != "https" {
			return linkedRef{}, false
		}
		u = next
	}
	return linkedRef{}, false
}

// TitleFromLink reads an IMDb, TMDB or TVDB link (or a bare IMDb id) in
// text. link is the address as written ("" when there is none); name is the
// title it points at, "Heat (1995)", or "" when that couldn't be found out.
func (e *Engine) TitleFromLink(ctx context.Context, text string) (name, link string) {
	u, raw := findLink(text)
	if u == nil {
		return "", ""
	}
	if u.Scheme != "https" {
		u.Scheme = "https"
	}
	l, ok := followLink(ctx, u)
	if !ok {
		return "", raw
	}
	if n := e.linkedTitle(ctx, l); n != "" {
		return n, raw
	}
	return l.name, raw
}

// linkedTitle asks TMDB what a link's id is called.
func (e *Engine) linkedTitle(ctx context.Context, l linkedRef) string {
	if l.id == "" || e.cfg.TMDBKey == "" {
		return ""
	}
	type hit struct {
		Title   string `json:"title"`
		Name    string `json:"name"`
		Release string `json:"release_date"`
		Aired   string `json:"first_air_date"`
	}
	label := func(h hit) string {
		n, d := h.Title, h.Release
		if n == "" {
			n, d = h.Name, h.Aired
		}
		if n != "" && len(d) >= 4 {
			return fmt.Sprintf("%s (%s)", n, d[:4])
		}
		return n
	}
	if l.site == "tmdb" {
		var h hit
		if e.tmdb(ctx, "/"+l.kind+"/"+url.PathEscape(l.id), nil, &h) != nil {
			return ""
		}
		return label(h)
	}
	var d struct {
		Movies []hit `json:"movie_results"`
		Shows  []hit `json:"tv_results"`
	}
	if e.tmdb(ctx, "/find/"+url.PathEscape(l.id), url.Values{"external_source": {l.site + "_id"}}, &d) != nil {
		return ""
	}
	switch {
	case l.kind != "movie" && len(d.Shows) > 0 && (l.kind == "tv" || len(d.Movies) == 0):
		return label(d.Shows[0])
	case len(d.Movies) > 0:
		return label(d.Movies[0])
	case len(d.Shows) > 0:
		return label(d.Shows[0])
	}
	return ""
}
