package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// The *arr apps besides Sonarr, Radarr and Whisparr. BackTrackarr only reads
// them: Lidarr, Readarr and Mylar3 add releases to the Calendar, Prowlarr
// and Bazarr report problems on Health.

// moreGet asks one of these apps for JSON. key goes in header, or in the
// query when header is "".
func moreGet(ctx context.Context, base, path string, q url.Values, header, key string, out any) error {
	if q == nil {
		q = url.Values{}
	}
	if header == "" {
		q.Set("apikey", key)
	}
	u := base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if header != "" {
		req.Header.Set(header, key)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := shelfHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(out)
}

// hasMoreCalendar: one of the apps that add to the Calendar is set up.
func (e *Engine) hasMoreCalendar() bool {
	m := e.cfg.More
	return (m.LidarrURL != "" && m.LidarrKey != "") || (m.ReadarrURL != "" && m.ReadarrKey != "") || (m.MylarURL != "" && m.MylarKey != "")
}

// moreCalendar is the album, book and comic releases between from and to.
// failed names the apps that didn't answer.
func (e *Engine) moreCalendar(ctx context.Context, from, to time.Time) (items []ComingSoon, failed []string) {
	m := e.cfg.More
	day := func(t time.Time) string { return t.UTC().Format("2006-01-02") }
	q := func(extra string) url.Values {
		return url.Values{"start": {day(from.Add(-24 * time.Hour))}, "end": {day(to.Add(24 * time.Hour))}, extra: {"true"}}
	}
	in := func(raw string) (time.Time, bool) {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			t, err = time.Parse("2006-01-02", raw)
		}
		return t, err == nil && !t.Before(from) && t.Before(to)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	run := func(name, url, key string, fetch func(context.Context) ([]ComingSoon, error)) {
		if url == "" || key == "" {
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			got, err := fetch(cctx)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed = append(failed, name)
				return
			}
			items = append(items, got...)
		}()
	}
	run("Lidarr", m.LidarrURL, m.LidarrKey, func(ctx context.Context) ([]ComingSoon, error) {
		var albums []struct {
			Title   string `json:"title"`
			Release string `json:"releaseDate"`
			Artist  struct {
				Name string `json:"artistName"`
			} `json:"artist"`
			Stats struct {
				Percent float64 `json:"percentOfTracks"`
			} `json:"statistics"`
		}
		if err := moreGet(ctx, m.LidarrURL, "/api/v1/calendar", q("includeArtist"), "X-Api-Key", m.LidarrKey, &albums); err != nil {
			return nil, err
		}
		var out []ComingSoon
		for _, a := range albums {
			if t, ok := in(a.Release); ok && a.Title != "" {
				out = append(out, ComingSoon{Kind: "album", Title: a.Artist.Name, Detail: a.Title, What: "album release", At: t.Unix(),
					Here: a.Stats.Percent >= 100, From: "Lidarr", DateOnly: true})
			}
		}
		return out, nil
	})
	run("Readarr", m.ReadarrURL, m.ReadarrKey, func(ctx context.Context) ([]ComingSoon, error) {
		var books []struct {
			Title   string `json:"title"`
			Release string `json:"releaseDate"`
			Author  struct {
				Name string `json:"authorName"`
			} `json:"author"`
			Stats struct {
				Files int `json:"bookFileCount"`
			} `json:"statistics"`
		}
		if err := moreGet(ctx, m.ReadarrURL, "/api/v1/calendar", q("includeAuthor"), "X-Api-Key", m.ReadarrKey, &books); err != nil {
			return nil, err
		}
		var out []ComingSoon
		for _, b := range books {
			if t, ok := in(b.Release); ok && b.Title != "" {
				detail := ""
				if b.Author.Name != "" {
					detail = "by " + b.Author.Name
				}
				out = append(out, ComingSoon{Kind: "book", Title: b.Title, Detail: detail, What: "book release", At: t.Unix(),
					Here: b.Stats.Files > 0, From: "Readarr", DateOnly: true})
			}
		}
		return out, nil
	})
	run("Mylar3", m.MylarURL, m.MylarKey, func(ctx context.Context) ([]ComingSoon, error) {
		type issue struct {
			Comic   string `json:"ComicName"`
			Display string `json:"DisplayComicName"`
			Issue   string `json:"IssueNumber"`
			Date    string `json:"IssueDate"`
			Status  string `json:"Status"`
		}
		// Mylar3 answers this one with a bare list (other commands wrap
		// theirs in success and data); a refusal is an object.
		var raw json.RawMessage
		if err := moreGet(ctx, m.MylarURL, "/api", url.Values{"cmd": {"getUpcoming"}, "include_downloaded_issues": {"Y"}}, "", m.MylarKey, &raw); err != nil {
			return nil, err
		}
		var res struct {
			Success *bool   `json:"success"`
			Data    []issue `json:"data"`
		}
		if json.Unmarshal(raw, &res.Data) != nil {
			if err := json.Unmarshal(raw, &res); err != nil || res.Success == nil || !*res.Success {
				return nil, errors.New("refused")
			}
		}
		var out []ComingSoon
		for _, c := range res.Data {
			if c.Display != "" {
				c.Comic = c.Display
			}
			if t, ok := in(c.Date); ok && c.Comic != "" {
				out = append(out, ComingSoon{Kind: "comic", Title: c.Comic, Detail: "#" + strings.TrimPrefix(c.Issue, "#"), What: "new issue", At: t.Unix(),
					Here: strings.EqualFold(c.Status, "Downloaded"), From: "Mylar3", DateOnly: true})
			}
		}
		return out, nil
	})
	wg.Wait()
	return items, failed
}

// MoreHealth is what Prowlarr and Bazarr report, for the Health page.
type MoreHealth struct {
	App      string   `json:"app"`
	OK       bool     `json:"ok"`
	Headline string   `json:"headline"`
	Details  []string `json:"details,omitempty"`
}

var moreHealthCache = struct {
	sync.Mutex
	at  time.Time
	out []MoreHealth
}{}

// MoreArrHealth asks Prowlarr for its health warnings and Bazarr for what's
// missing subtitles. Answers are kept for five minutes.
func (e *Engine) MoreArrHealth(ctx context.Context) []MoreHealth {
	moreHealthCache.Lock()
	if time.Since(moreHealthCache.at) < 5*time.Minute {
		out := moreHealthCache.out
		moreHealthCache.Unlock()
		return out
	}
	moreHealthCache.Unlock()
	m := e.cfg.More
	var out []MoreHealth
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if m.ProwlarrURL != "" && m.ProwlarrKey != "" {
		h := MoreHealth{App: "Prowlarr"}
		var list []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		}
		if err := moreGet(cctx, m.ProwlarrURL, "/api/v1/health", nil, "X-Api-Key", m.ProwlarrKey, &list); err != nil {
			h.Headline = "Couldn't reach Prowlarr. Test it on Connections."
		} else {
			for _, l := range list {
				h.Details = append(h.Details, l.Message)
			}
			h.OK = len(list) == 0
			h.Headline = "No indexer problems."
			if !h.OK {
				h.Headline = countOf(len(list), "problem", "problems") + " to look at in Prowlarr."
			}
		}
		out = append(out, h)
	}
	if m.BazarrURL != "" && m.BazarrKey != "" {
		h := MoreHealth{App: "Bazarr"}
		var b struct {
			Episodes  int `json:"episodes"`
			Movies    int `json:"movies"`
			Providers int `json:"providers"`
		}
		if err := moreGet(cctx, m.BazarrURL, "/api/badges", nil, "X-API-KEY", m.BazarrKey, &b); err != nil {
			h.Headline = "Couldn't reach Bazarr. Test it on Connections."
		} else {
			h.OK = b.Episodes == 0 && b.Movies == 0 && b.Providers == 0
			h.Headline = "Nothing is missing subtitles."
			var parts []string
			if b.Episodes > 0 {
				parts = append(parts, countOf(b.Episodes, "episode", "episodes"))
			}
			if b.Movies > 0 {
				parts = append(parts, countOf(b.Movies, "movie", "movies"))
			}
			if len(parts) > 0 {
				verb := " are"
				if b.Episodes+b.Movies == 1 {
					verb = " is"
				}
				h.Headline = strings.Join(parts, " and ") + verb + " missing subtitles."
			}
			if b.Providers > 0 {
				h.Details = append(h.Details, countOf(b.Providers, "subtitle provider is", "subtitle providers are")+" paused for now (too many tries).")
			}
		}
		out = append(out, h)
	}
	moreHealthCache.Lock()
	moreHealthCache.at, moreHealthCache.out = time.Now(), out
	moreHealthCache.Unlock()
	return out
}

func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return withCommas(n) + " " + many
}

// withCommas writes 28899 as 28,899.
func withCommas(n int) string {
	s := fmt.Sprint(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}
