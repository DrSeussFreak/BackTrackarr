package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Frontarr uses the *arr apps through here, so their keys stay in this app:
// it names one copy by its slot (RADARR, RADARR_2) and the path after the
// app's API base; this app adds the address and key. Only what Frontarr's
// screens use is let through: reading, searching, adding, monitoring,
// grabbing a release, the queue, history and deleting titles. Settings,
// backups, updates and restarts are not.

func validSlot(kind, prefix, slot string) bool {
	if slot == prefix {
		return true
	}
	n, err := strconv.Atoi(strings.TrimPrefix(slot, prefix+"_"))
	return strings.HasPrefix(slot, prefix+"_") && err == nil && n >= 2 && n <= 9 && multiArr(kind)
}

// sharedArrEdit renames, removes, or changes the address of one copy while
// keeping its saved key. It answers false when the request needs the usual
// save instead (a new address with a new key).
func (s *Server) sharedArrEdit(w http.ResponseWriter, r *http.Request, kind, prefix, slot, addr, key, name string, remove bool) bool {
	if !validSlot(kind, prefix, slot) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return true
	}
	have := strings.TrimRight(config.Value(slot+"_URL"), "/")
	ch := map[string]string{}
	switch {
	case remove:
		ch[slot+"_URL"], ch[slot+"_API_KEY"], ch[slot+"_NAME"] = "", "", ""
	case key == "":
		if have == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return true
		}
		if a := strings.TrimSpace(addr); a != "" {
			u, err := url.Parse(a)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				http.Error(w, "bad request", http.StatusBadRequest)
				return true
			}
			ch[slot+"_URL"] = strings.TrimRight(u.String(), "/")
		}
	default:
		if strings.TrimSpace(name) == "" {
			return false
		}
	}
	if !remove && strings.TrimSpace(name) != "" {
		ch[slot+"_NAME"] = strings.ToLower(strings.TrimSpace(name))
	}
	if len(ch) == 0 {
		writeJSON(w, map[string]any{"ok": true, "changed": false})
		return true
	}
	if err := s.saveSettings(r.Context(), ch, nil); err != nil {
		s.fail(w, err)
		return true
	}
	if readAtStart(kind) {
		s.requestRestart()
	}
	if key != "" { // a new key as well: let the usual save write it
		return false
	}
	writeJSON(w, map[string]any{"ok": true, "changed": true})
	return true
}

var arrAPIBase = map[string]string{"sonarr": "/api/v3", "radarr": "/api/v3", "whisparr": "/api/v3",
	"lidarr": "/api/v1", "readarr": "/api/v1", "prowlarr": "/api/v1", "bazarr": "/api", "mylar": "/api"}

// arrRead is what may be read; arrWrite what may be changed, by method.
var arrRead = []string{"system/status", "health", "queue", "calendar", "wanted", "history", "series", "episode",
	"episodefile", "movie", "moviefile", "artist", "album", "track", "trackfile", "author", "book", "bookfile",
	"qualityprofile", "rootfolder", "tag", "metadataprofile", "languageprofile", "release", "blocklist", "indexer",
	"command", "parse", "badges", "episodes", "movies", "providers", "subtitles", "system/languages"}

var arrWrite = map[string][]string{
	"POST": {"series", "movie", "artist", "author", "release", "command", "history/failed",
		"providers/episodes", "providers/movies"},
	"PUT": {"series", "episode/monitor", "episode", "movie", "movie/editor", "series/editor", "artist", "album/monitor",
		"album", "author", "book/monitor", "book"},
	"DELETE": {"series", "movie", "artist", "author", "queue", "episodefile", "moviefile", "trackfile", "bookfile", "blocklist"},
	"PATCH":  {"episodes/subtitles", "movies/subtitles"},
}

// arrCommands are the tasks Frontarr may start: searches and refreshes.
var arrCommands = map[string]bool{"EpisodeSearch": true, "SeasonSearch": true, "SeriesSearch": true,
	"MissingEpisodeSearch": true, "CutoffUnmetEpisodeSearch": true, "MoviesSearch": true, "MissingMoviesSearch": true,
	"CutoffUnmetMoviesSearch": true, "AlbumSearch": true, "ArtistSearch": true, "MissingAlbumSearch": true,
	"BookSearch": true, "AuthorSearch": true, "MissingBookSearch": true, "RefreshSeries": true, "RefreshMovie": true,
	"RefreshArtist": true, "RefreshAuthor": true, "RescanSeries": true, "RescanMovie": true}

// mylarCmds: Mylar3 takes everything as ?cmd=; only these.
var mylarCmds = map[string]bool{"getVersion": true, "getIndex": true, "getWanted": true, "getUpcoming": true,
	"getComic": true, "getHistory": true, "findComic": true, "addComic": true, "queueIssue": true, "forceSearch": true}

func under(path string, list []string) bool {
	for _, p := range list {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

// arrAllowed says whether Frontarr may make this call.
func arrAllowed(kind, method, path string, q url.Values, body []byte) bool {
	if strings.Contains(path, "..") || strings.Contains(path, "//") {
		return false
	}
	if kind == "mylar" {
		return path == "" && method == "GET" && mylarCmds[q.Get("cmd")]
	}
	if method == "GET" {
		return under(path, arrRead)
	}
	if !under(path, arrWrite[method]) {
		return false
	}
	if path == "command" {
		var c struct{ Name string }
		return json.Unmarshal(body, &c) == nil && arrCommands[c.Name]
	}
	return true
}

var arrProxyHTTP = &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func arrFail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	// "from" tells Frontarr this is BackTrackarr speaking, not the app.
	json.NewEncoder(w).Encode([]map[string]string{{"errorMessage": msg, "from": "backtrackarr"}})
}

// frontarrArr is the pass-through: /api/frontarr/arr/{slot}/{path...}.
func (s *Server) frontarrArr(w http.ResponseWriter, r *http.Request) {
	slot, path := r.PathValue("slot"), strings.Trim(r.PathValue("path"), "/")
	var app *sharedArr
	for _, a := range sharedArrs() {
		if a.Slot == slot {
			app = &a
			break
		}
	}
	if app == nil {
		arrFail(w, http.StatusNotFound, "That app isn't set up in BackTrackarr.")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		arrFail(w, http.StatusBadRequest, "bad request")
		return
	}
	q := r.URL.Query()
	if !arrAllowed(app.Kind, r.Method, path, q, body) {
		arrFail(w, http.StatusForbidden, "Frontarr can't do that through BackTrackarr.")
		return
	}
	title := app.Name
	if title != "" {
		title = strings.ToUpper(title[:1]) + title[1:]
	}
	if app.Kind == "mylar" {
		q.Set("apikey", app.Key)
	}
	u := app.URL + arrAPIBase[app.Kind]
	if path != "" {
		u += "/" + path
	}
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	var rd io.Reader
	if len(body) > 0 {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, u, rd)
	if err != nil {
		arrFail(w, http.StatusBadGateway, "That address isn't valid.")
		return
	}
	req.Header.Set("X-Api-Key", app.Key)
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := arrProxyHTTP.Do(req)
	if err != nil {
		arrFail(w, http.StatusBadGateway, "Couldn't reach "+title+".")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		arrFail(w, http.StatusBadGateway, title+" refused the API key saved in BackTrackarr.")
		return
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, io.LimitReader(resp.Body, 32<<20))
}
