package web

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Audiobookshelf as JSON, for Frontarr. BackTrackarr keeps the address and
// the API token; Frontarr asks here and never sees the token. Reads are open
// to anyone with Books. Audiobookshelf's token is one person's (the owner's),
// so only the owner's listening place is written back: starting a listening
// session, keeping it in step, closing it, and setting the place by hand.
// Nothing else is ever written to Audiobookshelf through here.

func (s *Server) routesAudiobookshelfAPI(admin *routeMux) {
	admin.HandleFunc("GET /api/audiobookshelf", s.apiShelfStatus)
	admin.HandleFunc("GET /api/audiobookshelf/{path...}", s.apiShelfPass)
	admin.HandleFunc("POST /api/audiobookshelf/{path...}", s.apiShelfPass)
	admin.HandleFunc("PATCH /api/audiobookshelf/{path...}", s.apiShelfPass)
}

const absID = `[A-Za-z0-9_-]{1,64}`

// absReads are the Audiobookshelf paths (after /api/) that may be read.
var absReads = []*regexp.Regexp{
	regexp.MustCompile(`^libraries$`),
	regexp.MustCompile(`^libraries/` + absID + `(/(items|series|authors|personalized|search|collections))?$`),
	regexp.MustCompile(`^items/` + absID + `$`),
	regexp.MustCompile(`^items/` + absID + `/cover$`),
	regexp.MustCompile(`^items/` + absID + `/file/` + absID + `$`),
	regexp.MustCompile(`^series/` + absID + `$`),
	regexp.MustCompile(`^authors/` + absID + `(/image)?$`),
	regexp.MustCompile(`^me$`), // the place in every book, and bookmarks; the token is taken out
	regexp.MustCompile(`^me/items-in-progress$`),
	regexp.MustCompile(`^me/progress/` + absID + `(/` + absID + `)?$`),
}

// absWrites are the only writes: the listening place, nothing else.
var absWrites = map[string][]*regexp.Regexp{
	http.MethodPost: {
		regexp.MustCompile(`^items/` + absID + `/play(/` + absID + `)?$`),
		regexp.MustCompile(`^session/` + absID + `/(sync|close)$`),
	},
	http.MethodPatch: {
		regexp.MustCompile(`^me/progress/` + absID + `(/` + absID + `)?$`),
	},
}

func absAllowed(method, path string) (ok, write bool) {
	list := absReads
	if method != http.MethodGet {
		list, write = absWrites[method], true
	}
	for _, re := range list {
		if re.MatchString(path) {
			return true, write
		}
	}
	return false, write
}

// apiShelfStatus says whether Audiobookshelf is connected, and whether this
// person's listening place is saved there.
func (s *Server) apiShelfStatus(w http.ResponseWriter, r *http.Request) {
	c := s.cfg.Shelf
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"connected": c.AudiobookshelfURL != "" && c.AudiobookshelfToken != "", "saves_place": permsOf(r).owner})
}

func (s *Server) apiShelfPass(w http.ResponseWriter, r *http.Request) {
	c := s.cfg.Shelf
	if c.AudiobookshelfURL == "" || c.AudiobookshelfToken == "" {
		http.Error(w, `{"error":"Audiobookshelf isn't connected in BackTrackarr."}`, http.StatusNotFound)
		return
	}
	path := strings.Trim(r.PathValue("path"), "/")
	ok, write := absAllowed(r.Method, path)
	if !ok {
		http.Error(w, `{"error":"Frontarr may not ask Audiobookshelf for that."}`, http.StatusForbidden)
		return
	}
	if write && !permsOf(r).owner {
		http.Error(w, `{"error":"Audiobookshelf keeps the owner's place only."}`, http.StatusForbidden)
		return
	}
	base, err := url.Parse(strings.TrimRight(c.AudiobookshelfURL, "/"))
	if err != nil || base.Host == "" {
		http.Error(w, `{"error":"BackTrackarr's Audiobookshelf address isn't valid."}`, http.StatusBadGateway)
		return
	}
	if write {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	}
	token := c.AudiobookshelfToken
	q := r.URL.Query()
	q.Del("token")
	p := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme, out.URL.Host = base.Scheme, base.Host
			out.URL.Path = strings.TrimRight(base.Path, "/") + "/api/" + path
			out.URL.RawPath = ""
			out.URL.RawQuery = q.Encode()
			out.Host = base.Host
			for _, h := range []string{"Cookie", "Authorization", frontarrPersonHeader, "X-Forwarded-For", "Origin", "Referer"} {
				out.Header.Del(h)
			}
			out.Header.Set("Authorization", "Bearer "+token)
		},
		ModifyResponse: func(res *http.Response) error {
			res.Header.Del("Set-Cookie")
			res.Header.Del("Access-Control-Allow-Origin")
			if !strings.Contains(res.Header.Get("Content-Type"), "json") {
				if res.Header.Get("Cache-Control") == "" {
					res.Header.Set("Cache-Control", "private, max-age=3600")
				}
				return nil
			}
			body, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
			res.Body.Close()
			if err != nil {
				return err
			}
			body = absScrub(body, token)
			res.Body = io.NopCloser(bytes.NewReader(body))
			res.ContentLength = int64(len(body))
			res.Header.Set("Content-Length", strconv.Itoa(len(body)))
			res.Header.Del("Content-Encoding")
			res.Header.Set("Cache-Control", "no-store")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			s.log.Warn("audiobookshelf pass-through", "path", path, "err", err)
			http.Error(w, `{"error":"Audiobookshelf didn't answer."}`, http.StatusBadGateway)
		},
	}
	p.ServeHTTP(w, r)
}

// absScrub drops anything that looks like a key from Audiobookshelf's answer,
// so the token (or anyone's) never leaves BackTrackarr.
func absScrub(body []byte, token string) []byte {
	var v any
	if json.Unmarshal(body, &v) == nil {
		v = absScrubValue(v)
		if b, err := json.Marshal(v); err == nil {
			body = b
		}
	}
	if token != "" {
		body = bytes.ReplaceAll(body, []byte(token), nil)
	}
	return body
}

func absScrubValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			switch strings.ToLower(k) {
			case "token", "accesstoken", "refreshtoken", "apikey", "password", "pash":
				delete(t, k)
			default:
				t[k] = absScrubValue(x)
			}
		}
	case []any:
		for i, x := range t {
			t[i] = absScrubValue(x)
		}
	}
	return v
}
