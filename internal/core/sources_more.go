package core

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
)

// More history sources: Kodi (watched movies and episodes) and MDBList
// (watchlist and lists). Both only read.

// ---------- Kodi (JSON-RPC, https://kodi.wiki/view/JSON-RPC_API) ----------

// kodiPage is how many items one JSON-RPC call asks for.
const kodiPage = 500

// kodiPatience is the time allowed for one call: a big library on a small
// box can be slow to answer.
const kodiPatience = 2 * time.Minute

type kodiRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// kodiCall sends one JSON-RPC request to Kodi's /jsonrpc.
func (e *Engine) kodiCall(ctx context.Context, method string, params map[string]any, out any) error {
	hdr := map[string]string{}
	if e.cfg.KodiUser != "" || e.cfg.KodiPassword != "" {
		hdr["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(e.cfg.KodiUser+":"+e.cfg.KodiPassword))
	}
	var res struct {
		Result json.RawMessage `json:"result"`
		Error  *kodiRPCError   `json:"error"`
	}
	body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params}
	err := shelfSearchJSON(withShelfTimeout(ctx, kodiPatience), e.cfg.KodiURL+"/jsonrpc", hdr, body, &res)
	var se shelfStatusError
	if errors.As(err, &se) && se.code == 401 {
		return errors.New("Kodi refused the username or password")
	}
	if err != nil {
		return err
	}
	if res.Error != nil {
		return fmt.Errorf("Kodi: %s", res.Error.Message)
	}
	return json.Unmarshal(res.Result, out)
}

// kodiIDs reads Kodi's uniqueid map ({"imdb":"tt…","tmdb":"603","tvdb":"…"}).
func kodiIDs(u map[string]string, imdb string) model.IDs {
	var ids model.IDs
	ids.IMDB = strings.TrimSpace(u["imdb"])
	if ids.IMDB == "" && strings.HasPrefix(imdb, "tt") {
		ids.IMDB = imdb
	}
	ids.TMDB, _ = strconv.Atoi(u["tmdb"])
	ids.TVDB, _ = strconv.Atoi(u["tvdb"])
	return ids
}

// kodiTime reads lastplayed, "2024-01-02 20:15:00" in Kodi's local time.
func kodiTime(s string) int64 {
	t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(s), time.Local)
	if err != nil {
		return 0
	}
	return t.Unix()
}

// kodiWatched is the filter for items played at least once.
var kodiWatched = map[string]any{"field": "playcount", "operator": "greaterthan", "value": "0"}

// pullKodi imports every watched movie and episode, with its last play
// time. Kodi keeps a play count and the last time, not each play, so one
// play per title is imported; importing again adds nothing new.
func (e *Engine) pullKodi(ctx context.Context, u *uniRun) error {
	type show struct {
		ID       int               `json:"tvshowid"`
		Title    string            `json:"title"`
		Year     int               `json:"year"`
		UniqueID map[string]string `json:"uniqueid"`
		IMDB     string            `json:"imdbnumber"`
	}
	shows := map[int]show{}
	for start := 0; ; start += kodiPage {
		var res struct {
			TVShows []show `json:"tvshows"`
			Limits  struct {
				Total int `json:"total"`
			} `json:"limits"`
		}
		if err := e.kodiCall(ctx, "VideoLibrary.GetTVShows", map[string]any{
			"properties": []string{"title", "year", "uniqueid", "imdbnumber"},
			"limits":     map[string]int{"start": start, "end": start + kodiPage},
		}, &res); err != nil {
			return err
		}
		for _, s := range res.TVShows {
			shows[s.ID] = s
		}
		if len(res.TVShows) < kodiPage || start+kodiPage >= res.Limits.Total {
			break
		}
	}

	for start := 0; ; start += kodiPage {
		var res struct {
			Movies []struct {
				Title      string            `json:"title"`
				Year       int               `json:"year"`
				Runtime    int               `json:"runtime"`
				LastPlayed string            `json:"lastplayed"`
				UniqueID   map[string]string `json:"uniqueid"`
				IMDB       string            `json:"imdbnumber"`
			} `json:"movies"`
			Limits struct {
				Total int `json:"total"`
			} `json:"limits"`
		}
		if err := e.kodiCall(ctx, "VideoLibrary.GetMovies", map[string]any{
			"properties": []string{"title", "year", "runtime", "playcount", "lastplayed", "uniqueid", "imdbnumber"},
			"filter":     kodiWatched,
			"limits":     map[string]int{"start": start, "end": start + kodiPage},
		}, &res); err != nil {
			return err
		}
		for _, mv := range res.Movies {
			at := kodiTime(mv.LastPlayed)
			if at <= 0 || mv.Title == "" {
				continue
			}
			m := model.Media{Kind: model.Movie, Title: mv.Title, Year: mv.Year, DurationS: mv.Runtime, IDs: kodiIDs(mv.UniqueID, mv.IMDB)}
			if err := u.emit(ctx, uniRec{media: &m, at: at, source: u.source}); err != nil {
				return err
			}
		}
		if len(res.Movies) < kodiPage || start+kodiPage >= res.Limits.Total {
			break
		}
	}

	for start := 0; ; start += kodiPage {
		var res struct {
			Episodes []struct {
				Title      string            `json:"title"`
				ShowTitle  string            `json:"showtitle"`
				ShowID     int               `json:"tvshowid"`
				Season     int               `json:"season"`
				Episode    int               `json:"episode"`
				Runtime    int               `json:"runtime"`
				LastPlayed string            `json:"lastplayed"`
				UniqueID   map[string]string `json:"uniqueid"`
			} `json:"episodes"`
			Limits struct {
				Total int `json:"total"`
			} `json:"limits"`
		}
		if err := e.kodiCall(ctx, "VideoLibrary.GetEpisodes", map[string]any{
			"properties": []string{"title", "showtitle", "tvshowid", "season", "episode", "runtime", "playcount", "lastplayed", "uniqueid"},
			"filter":     kodiWatched,
			"limits":     map[string]int{"start": start, "end": start + kodiPage},
		}, &res); err != nil {
			return err
		}
		for _, ep := range res.Episodes {
			at := kodiTime(ep.LastPlayed)
			if at <= 0 || ep.ShowTitle == "" {
				continue
			}
			sh := shows[ep.ShowID]
			m := model.Media{Kind: model.Episode, Title: ep.Title, ShowTitle: ep.ShowTitle, Year: sh.Year,
				Season: ep.Season, Episode: ep.Episode, DurationS: ep.Runtime,
				IDs: kodiIDs(ep.UniqueID, ""), ShowIDs: kodiIDs(sh.UniqueID, sh.IMDB)}
			if err := u.emit(ctx, uniRec{media: &m, at: at, source: u.source}); err != nil {
				return err
			}
		}
		if len(res.Episodes) < kodiPage || start+kodiPage >= res.Limits.Total {
			break
		}
	}
	return nil
}

// ---------- MDBList watchlist and lists ----------

// pullMDBList keeps your MDBList watchlist and lists here, as watchlist and
// list records, the same as a Trakt export's. Plays and ratings go the other
// way, through the MDBList service on Sync.
func (e *Engine) pullMDBList(ctx context.Context, u *uniRun) error {
	d := &sinks.MDBList{BaseURL: e.cfg.MDBListURL, Key: e.cfg.MDBListKey}
	keep := func(kind, list string, items []sinks.MDBListItem) error {
		for _, it := range items {
			raw := it.Raw
			if list != "" {
				raw, _ = json.Marshal(map[string]any{"list": list, "item": it.Raw})
			}
			title := it.Title
			if it.Year > 0 {
				title = fmt.Sprintf("%s (%d)", it.Title, it.Year)
			}
			if err := u.emit(ctx, uniRec{source: "mdblist", kind: kind, title: title, raw: raw}); err != nil {
				return err
			}
		}
		return nil
	}
	wl, err := d.Watchlist(ctx)
	if err != nil {
		return mdblistErr(err)
	}
	if err := keep("watchlist", "", wl); err != nil {
		return err
	}
	lists, err := d.Lists(ctx)
	if err != nil {
		return mdblistErr(err)
	}
	for _, l := range lists {
		items, err := d.ListItems(ctx, l.ID)
		if err != nil {
			return mdblistErr(err)
		}
		if err := keep("list", l.Name, items); err != nil {
			return err
		}
	}
	return nil
}

func mdblistErr(err error) error {
	switch sinks.StatusOf(err) {
	case 401, 403:
		return errors.New("MDBList refused the API key")
	case 429:
		return errors.New("MDBList's daily limit is used up; it resets at midnight UTC")
	}
	return err
}
