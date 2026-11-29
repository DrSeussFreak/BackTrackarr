package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Covers and details for comics (Comic Vine, with your free key) and books
// (Google Books, which needs no key). Like movie and show details, nothing is
// fetched until an item's page is opened; the answer is kept for a month and
// the cover is kept on disk.

const coverKV = "cover|" // + short hash: the address a cover is fetched from

var (
	htmlTag = regexp.MustCompile(`<[^>]*>`)
	spaces  = regexp.MustCompile(`\s+`)

	// Comic Vine allows 200 requests an hour per kind, and asks for no bursts.
	cvMu   sync.Mutex
	cvLast time.Time
	cvGap  = 1100 * time.Millisecond
)

func plainText(s string) string {
	s = strings.NewReplacer("</p>", "\n", "<br>", "\n", "<br/>", "\n", "<br />", "\n").Replace(s)
	s = html.UnescapeString(htmlTag.ReplaceAllString(s, ""))
	var paras []string
	for _, p := range strings.Split(s, "\n") {
		if p = strings.TrimSpace(spaces.ReplaceAllString(p, " ")); p != "" {
			paras = append(paras, p)
		}
	}
	out := strings.Join(paras, " ")
	if len(out) > 1500 {
		out = out[:1500] + "…"
	}
	return out
}

// coverPath remembers where a cover comes from and returns its address on
// this site. Only addresses a details lookup returned are ever fetched.
func (e *Engine) coverPath(ctx context.Context, src string) string {
	u, err := url.Parse(src)
	if err != nil || u.Host == "" {
		return ""
	}
	if !e.ownSource(src) {
		u.Scheme = "https" // Google hands out http addresses for its covers
	}
	sum := sha256.Sum256([]byte(u.String()))
	name := hex.EncodeToString(sum[:10])
	if e.st.SetKV(ctx, coverKV+name, u.String()) != nil {
		return ""
	}
	return "/art/cover/" + name
}

// ownSource reports whether an address is under one of the configured
// lookup services (which only differ from the real ones in tests).
func (e *Engine) ownSource(src string) bool {
	return strings.HasPrefix(src, e.cfg.ComicVineURL+"/") || strings.HasPrefix(src, e.cfg.GoogleBooksURL+"/")
}

var coverHosts = []string{"comicvine.gamespot.com", "gamespot.com", "books.google.com", "googleusercontent.com", "books.googleapis.com"}

func (e *Engine) fetchCover(ctx context.Context, name string) ([]byte, error) {
	src, _ := e.st.GetKV(ctx, coverKV+name)
	u, err := url.Parse(src)
	if err != nil || src == "" {
		return nil, errors.New("no such picture")
	}
	allowed := e.ownSource(src)
	for _, h := range coverHosts {
		if u.Scheme == "https" && (u.Hostname() == h || strings.HasSuffix(u.Hostname(), "."+h)) {
			allowed = true
		}
	}
	if !allowed {
		return nil, errors.New("no such picture")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "BackTrackarr/"+model.Version)
	resp, err := shelfHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("cover: %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

// ---------- Comic Vine ----------

func (e *Engine) comicVine(ctx context.Context, path string, q url.Values, out any) error {
	cvMu.Lock()
	if wait := cvGap - time.Since(cvLast); wait > 0 {
		select {
		case <-ctx.Done():
			cvMu.Unlock()
			return ctx.Err()
		case <-time.After(wait):
		}
	}
	cvLast = time.Now()
	cvMu.Unlock()
	q.Set("api_key", e.cfg.ComicVineKey)
	q.Set("format", "json")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.cfg.ComicVineURL+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "BackTrackarr/"+model.Version) // Comic Vine turns away requests with no name
	resp, err := shelfHTTP.Do(req)
	if err != nil {
		return errors.New("comic vine: request failed") // the address holds the key
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("comic vine: %s", resp.Status)
	}
	var env struct {
		Status  int             `json:"status_code"`
		Error   string          `json:"error"`
		Results json.RawMessage `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&env); err != nil {
		return err
	}
	if env.Status != 1 {
		return fmt.Errorf("comic vine: %s", env.Error)
	}
	return json.Unmarshal(env.Results, out)
}

func issueNumber(s string) string {
	s = strings.TrimLeft(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "#")), "0")
	if s == "" {
		return "0"
	}
	return s
}

// ComicInfo describes one comic from Comic Vine: its series is found by
// name (closest start year, same publisher when known), then the issue by
// number.
func (e *Engine) ComicInfo(ctx context.Context, c store.Comic) TitleInfo {
	if e.cfg.ComicVineKey == "" || c.Series == "" {
		return TitleInfo{}
	}
	key := fmt.Sprintf("cv|%s|%s|%s", store.NormTitle(c.Series), issueNumber(c.Issue), time.Now().Format("2006-01"))
	if v, _ := e.st.GetKV(ctx, key); v != "" {
		var info TitleInfo
		if json.Unmarshal([]byte(v), &info) == nil {
			return info
		}
	}
	var vols []struct {
		ID        int    `json:"id"`
		Name      string `json:"name"`
		StartYear string `json:"start_year"`
		Publisher *struct {
			Name string `json:"name"`
		} `json:"publisher"`
	}
	if err := e.comicVine(ctx, "/volumes/", url.Values{"filter": {"name:" + c.Series}, "limit": {"30"},
		"field_list": {"id,name,start_year,publisher"}}, &vols); err != nil {
		e.log.Warn("comic vine", "err", err)
		return TitleInfo{}
	}
	year := 0
	for _, d := range []string{c.ReleaseDate, c.CoverDate} {
		if len(d) >= 4 && year == 0 {
			year, _ = strconv.Atoi(d[:4])
		}
	}
	best, bestScore := 0, -1<<30
	for _, v := range vols {
		if store.NormTitle(v.Name) != store.NormTitle(c.Series) {
			continue
		}
		score := 0
		if v.Publisher != nil && c.Publisher != "" && strings.EqualFold(v.Publisher.Name, c.Publisher) {
			score += 100
		}
		if start, _ := strconv.Atoi(v.StartYear); start > 0 && year > 0 {
			if start > year {
				score -= 1000 // a series can't start after this issue came out
			} else {
				score -= year - start
			}
		}
		if score > bestScore {
			best, bestScore = v.ID, score
		}
	}
	info := TitleInfo{}
	save := func() TitleInfo {
		if b, err := json.Marshal(info); err == nil {
			_ = e.st.SetKV(ctx, key, string(b))
		}
		return info
	}
	if best == 0 {
		return save() // not on Comic Vine under that name: don't ask again this month
	}
	var issues []struct {
		ID    int    `json:"id"`
		Name  string `json:"name"`
		Deck  string `json:"deck"`
		Desc  string `json:"description"`
		Cover string `json:"cover_date"`
		Store string `json:"store_date"`
		Image *struct {
			Medium string `json:"medium_url"`
			Small  string `json:"small_url"`
		} `json:"image"`
	}
	if err := e.comicVine(ctx, "/issues/", url.Values{"filter": {fmt.Sprintf("volume:%d,issue_number:%s", best, issueNumber(c.Issue))}, "limit": {"1"},
		"field_list": {"id,name,deck,description,cover_date,store_date,image"}}, &issues); err != nil {
		e.log.Warn("comic vine", "err", err)
		return TitleInfo{}
	}
	if len(issues) == 0 {
		return save()
	}
	is := issues[0]
	info = TitleInfo{Summary: plainText(is.Desc), Tagline: is.Name, Released: is.Store, From: "Comic Vine"}
	if info.Summary == "" {
		info.Summary = plainText(is.Deck)
	}
	if info.Released == "" {
		info.Released = is.Cover
	}
	if is.Image != nil {
		src := is.Image.Medium
		if src == "" {
			src = is.Image.Small
		}
		info.Poster = e.coverPath(ctx, src)
	}
	var detail struct {
		People []struct {
			Name string `json:"name"`
			Role string `json:"role"`
		} `json:"person_credits"`
	}
	if err := e.comicVine(ctx, fmt.Sprintf("/issue/4000-%d/", is.ID), url.Values{"field_list": {"person_credits"}}, &detail); err == nil {
		for _, p := range detail.People {
			if len(info.Cast) < 10 {
				who := p.Name
				if p.Role != "" {
					who += " (" + p.Role + ")"
				}
				info.Cast = append(info.Cast, who)
			}
		}
	}
	return save()
}

// ---------- Google Books ----------

// BookInfo describes a book or audiobook from Google Books, found by ISBN
// when there is one, else by title and author.
func (e *Engine) BookInfo(ctx context.Context, it store.ShelfItem) TitleInfo {
	if it.MediaType == "game" || it.Title == "" {
		return TitleInfo{}
	}
	query := "intitle:" + it.Title
	if it.Creator != "" {
		query += " inauthor:" + strings.Split(it.Creator, ",")[0]
	}
	if isbn := strings.NewReplacer("-", "", " ", "").Replace(cleanISBN(it.ISBN)); isbn != "" {
		query = "isbn:" + isbn
	}
	sum := sha256.Sum256([]byte(query))
	key := fmt.Sprintf("gb|%s|%s", hex.EncodeToString(sum[:8]), time.Now().Format("2006-01"))
	if v, _ := e.st.GetKV(ctx, key); v != "" {
		var info TitleInfo
		if json.Unmarshal([]byte(v), &info) == nil {
			return info
		}
	}
	q := url.Values{"q": {query}, "maxResults": {"3"}, "printType": {"books"}}
	if e.cfg.GoogleBooksKey != "" {
		q.Set("key", e.cfg.GoogleBooksKey)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.cfg.GoogleBooksURL+"/volumes?"+q.Encode(), nil)
	if err != nil {
		return TitleInfo{}
	}
	resp, err := shelfHTTP.Do(req)
	if err != nil {
		return TitleInfo{}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		e.log.Warn("google books", "status", resp.Status)
		return TitleInfo{}
	}
	var res struct {
		Items []struct {
			Info struct {
				Title       string   `json:"title"`
				Subtitle    string   `json:"subtitle"`
				Authors     []string `json:"authors"`
				Publisher   string   `json:"publisher"`
				Published   string   `json:"publishedDate"`
				Description string   `json:"description"`
				Pages       int      `json:"pageCount"`
				Categories  []string `json:"categories"`
				Images      struct {
					Thumbnail string `json:"thumbnail"`
					Small     string `json:"smallThumbnail"`
				} `json:"imageLinks"`
			} `json:"volumeInfo"`
		} `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&res); err != nil {
		return TitleInfo{}
	}
	info := TitleInfo{}
	for _, item := range res.Items {
		v := item.Info
		// A search by name can return a different book: the titles must agree.
		if !strings.HasPrefix(query, "isbn:") && !strings.Contains(store.NormTitle(v.Title+" "+v.Subtitle), store.NormTitle(it.Title)) &&
			!strings.Contains(store.NormTitle(it.Title), store.NormTitle(v.Title)) {
			continue
		}
		info = TitleInfo{Summary: plainText(v.Description), Tagline: v.Subtitle, Genres: v.Categories, Cast: v.Authors, Released: v.Published,
			Studio: v.Publisher, Pages: v.Pages, From: "Google Books"}
		src := v.Images.Thumbnail
		if src == "" {
			src = v.Images.Small
		}
		if src != "" {
			info.Poster = e.coverPath(ctx, src)
		}
		break
	}
	if b, err := json.Marshal(info); err == nil {
		_ = e.st.SetKV(ctx, key, string(b))
	}
	return info
}
