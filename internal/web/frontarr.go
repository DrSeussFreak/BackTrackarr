package web

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/auth"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// frontarrPlay opens a title of the Plex library in Frontarr: Frontarr's
// titles go by Plex's own key, which the archive here knows.
func (s *Server) frontarrPlay(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if s.frontarrAddr() == "" {
		http.Error(w, "Frontarr isn't set up. Add its address in Settings.", http.StatusNotFound)
		return
	}
	year, _ := strconv.Atoi(q.Get("year"))
	hits, err := s.st.PlexMovies(r.Context(), q.Get("title"), year)
	if q.Get("kind") == "show" {
		hits, err = s.st.PlexShows(r.Context(), q.Get("title"))
	}
	if err != nil || len(hits) == 0 || !plexKey.MatchString(hits[0].RatingKey) {
		http.Error(w, "That title isn't in the Plex library any more.", http.StatusNotFound)
		return
	}
	http.Redirect(w, r, s.frontarrAddr()+"/#/title/"+url.PathEscape(hits[0].RatingKey), http.StatusFound)
}

// ---- pairing with Frontarr, without copying keys ----
//
// Frontarr finds this app on the network and asks to pair. The request waits
// here (10 minutes) until the admin allows it on /frontarr/pair; then this
// app makes an API key named "Frontarr", hands it over once, and keeps
// Frontarr's address for the Play in Frontarr links.

type pairAsk struct {
	ID, Name, URL, Code, secret, key string
	At                               time.Time
	State                            string // waiting, allowed, denied, taken
	token                            string
}

var pairing = struct {
	sync.Mutex
	asks map[string]*pairAsk
	url  string // Frontarr's address once paired, before a restart reads it from settings
	key  string // and the key it gave
}{asks: map[string]*pairAsk{}}

func (s *Server) frontarrAddr() string {
	pairing.Lock()
	defer pairing.Unlock()
	if pairing.url != "" {
		return pairing.url
	}
	return s.cfg.FrontarrURL
}

func pairTidy() {
	for id, a := range pairing.asks {
		if time.Since(a.At) > 10*time.Minute {
			delete(pairing.asks, id)
		}
	}
}

// pairAskIn is Frontarr's request. It carries no rights of its own.
func (s *Server) pairAskIn(w http.ResponseWriter, r *http.Request) {
	var in struct{ Name, URL, Code, Secret, Key string }
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || len(in.Secret) < 32 || len(in.Code) != 6 {
		jsonError(w, http.StatusBadRequest, "That isn't a pairing request.")
		return
	}
	u, err := url.Parse(in.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		jsonError(w, http.StatusBadRequest, "Frontarr's address isn't valid.")
		return
	}
	pairing.Lock()
	defer pairing.Unlock()
	pairTidy()
	if len(pairing.asks) >= 5 {
		jsonError(w, http.StatusTooManyRequests, "Too many pairing requests. Try again in a few minutes.")
		return
	}
	a := &pairAsk{ID: auth.Token(8), Name: in.Name, URL: strings.TrimRight(in.URL, "/"), Code: in.Code, secret: store.HashSecret(in.Secret), key: in.Key, At: time.Now(), State: "waiting"}
	if len(a.Name) > 60 {
		a.Name = a.Name[:60]
	}
	pairing.asks[a.ID] = a
	answerJSON(w, M{"id": a.ID, "allow": "/frontarr/pair"})
}

// pairCheck tells Frontarr how its request stands, and hands the key over once.
func (s *Server) pairCheck(w http.ResponseWriter, r *http.Request) {
	pairing.Lock()
	defer pairing.Unlock()
	a := pairing.asks[r.PathValue("id")]
	if a == nil || store.HashSecret(r.Header.Get("X-Pair-Secret")) != a.secret {
		jsonError(w, http.StatusNotFound, "That pairing request ran out. Start again.")
		return
	}
	out := M{"state": a.State}
	if a.State == "allowed" {
		out["token"], a.token, a.State = a.token, "", "taken"
		delete(pairing.asks, a.ID)
	}
	answerJSON(w, out)
}

func (s *Server) pairPage(w http.ResponseWriter, r *http.Request) {
	pairing.Lock()
	pairTidy()
	var list []pairAsk
	for _, a := range pairing.asks {
		if a.State == "waiting" {
			list = append(list, *a)
		}
	}
	pairing.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	var b strings.Builder
	b.WriteString(`<!doctype html><meta name="viewport" content="width=device-width"><title>Frontarr</title><link rel="stylesheet" href="/static/app.css"><main style="max-width:640px;margin:40px auto;padding:0 16px"><h1>Frontarr</h1>`)
	if a := s.frontarrAddr(); a != "" {
		b.WriteString(`<p>Paired with Frontarr at <a href="` + html.EscapeString(a) + `" target="_blank" rel="noopener">` + html.EscapeString(a) + `</a>.</p>`)
		b.WriteString(s.frontarrNow(r.Context()))
	}
	if len(list) == 0 {
		b.WriteString(`<p>No Frontarr is asking right now. In Frontarr, open Connections and choose Pair.</p>`)
	}
	for _, a := range list {
		fmt.Fprintf(&b, `<section style="margin:20px 0;padding:16px;border:1px solid #8884;border-radius:10px"><p><b>%s</b> at %s wants to pair.</p><p>Check that Frontarr shows the code <b style="font-size:1.4em;letter-spacing:.15em">%s</b>.</p>`+
			`<form method="post" action="/frontarr/pair/%s/allow" style="display:inline"><button>Allow</button></form> `+
			`<form method="post" action="/frontarr/pair/%s/deny" style="display:inline"><button class="ghost">Deny</button></form></section>`,
			html.EscapeString(a.Name), html.EscapeString(a.URL), a.Code, a.ID, a.ID)
	}
	b.WriteString(`</main>`)
	io.WriteString(w, b.String())
}

func (s *Server) pairAnswer(w http.ResponseWriter, r *http.Request) {
	pairing.Lock()
	a := pairing.asks[r.PathValue("id")]
	if a == nil || a.State != "waiting" {
		pairing.Unlock()
		s.flash(w, r, "/frontarr/pair", "That request ran out.")
		return
	}
	if r.PathValue("do") != "allow" {
		a.State = "denied"
		pairing.Unlock()
		s.flash(w, r, "/frontarr/pair", "Denied.")
		return
	}
	tok := "bt_" + auth.Token(32)
	if err := s.st.AddAPIToken(r.Context(), store.HashSecret(tok), s.cfg.AdminUser, "Frontarr"); err != nil {
		pairing.Unlock()
		s.fail(w, err)
		return
	}
	a.State, a.token, pairing.url, pairing.key = "allowed", tok, a.URL, a.key
	addr, key := a.URL, a.key
	pairing.Unlock()
	set := map[string]string{"FRONTARR_URL": addr}
	if key != "" {
		set["FRONTARR_API_KEY"] = key
	}
	s.saveSettings(r.Context(), set, nil)
	s.flash(w, r, "/frontarr/pair", "Paired with Frontarr.")
}

func (s *Server) frontarrKey() string {
	pairing.Lock()
	defer pairing.Unlock()
	if pairing.key != "" {
		return pairing.key
	}
	return s.cfg.FrontarrKey
}

var frontarrClient = &http.Client{Timeout: 6 * time.Second}

// frontarrGet reads Frontarr's API with the key it gave when pairing.
func (s *Server) frontarrGet(ctx context.Context, path string, out any) error {
	addr, key := s.frontarrAddr(), s.frontarrKey()
	if addr == "" || key == "" {
		return fmt.Errorf("not paired")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", addr+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := frontarrClient.Do(req)
	if err != nil {
		return fmt.Errorf("Frontarr isn't answering")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Frontarr answered HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

// frontarrNow is Frontarr's state and what is playing there now.
func (s *Server) frontarrNow(ctx context.Context) string {
	if s.frontarrKey() == "" {
		return `<p class="muted">Pair again from Frontarr to see what it is playing here.</p>`
	}
	var me struct {
		SignedIn bool   `json:"signedIn"`
		Name     string `json:"name"`
		Server   string `json:"server"`
	}
	if err := s.frontarrGet(ctx, "/api/me", &me); err != nil || !me.SignedIn {
		msg := "Frontarr didn't accept the key. Pair again from Frontarr."
		if err != nil {
			msg = err.Error() + "."
		}
		return `<p class="bad">` + html.EscapeString(msg) + `</p>`
	}
	var act struct {
		Streams []struct {
			Who, Title, Show, Device, State, Mode string
			Season, Episode                       int
		} `json:"streams"`
	}
	s.frontarrGet(ctx, "/api/activity", &act)
	var b strings.Builder
	fmt.Fprintf(&b, `<p>Connected to Plex server <b>%s</b>, as %s.</p><h2>Playing now</h2>`, html.EscapeString(me.Server), html.EscapeString(me.Name))
	if len(act.Streams) == 0 {
		b.WriteString(`<p class="muted">Nothing is playing.</p>`)
	}
	for _, x := range act.Streams {
		t := x.Title
		if x.Show != "" {
			t = fmt.Sprintf("%s S%02dE%02d %s", x.Show, x.Season, x.Episode, x.Title)
		}
		fmt.Fprintf(&b, `<p><b>%s</b> · %s on %s · %s, %s</p>`, html.EscapeString(t), html.EscapeString(x.Who), html.EscapeString(x.Device), html.EscapeString(x.State), html.EscapeString(x.Mode))
	}
	return b.String()
}
