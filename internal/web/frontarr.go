package web

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/auth"
	"github.com/DrSeussFreak/BackTrackarr/internal/config"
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
	var in struct{ Name, URL, Away, Code, Secret, Key, Invite string }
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
	if in.Invite != "" && takeInvite(in.Invite) {
		// The admin chose this Frontarr here a moment ago.
		if err := s.pairAllow(r.Context(), a); err != nil {
			jsonError(w, http.StatusInternalServerError, "Couldn't make a key.")
			return
		}
		s.log.Info("paired with Frontarr from an invite", "url", a.URL)
	}
	answerJSON(w, M{"id": a.ID, "allow": "/frontarr/pair"})
}

// pairAllow makes the key for an ask and keeps Frontarr's address and key.
// pairing must be locked.
func (s *Server) pairAllow(ctx context.Context, a *pairAsk) error {
	tok := "bt_" + auth.Token(32)
	if err := s.st.AddAPIToken(ctx, store.HashSecret(tok), s.cfg.AdminUser, "Frontarr"); err != nil {
		return err
	}
	a.State, a.token, pairing.url, pairing.key = "allowed", tok, a.URL, a.key
	set := map[string]string{"FRONTARR_URL": a.URL}
	if a.key != "" {
		set["FRONTARR_API_KEY"] = a.key
	}
	return s.saveSettings(ctx, set, nil)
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
	if len(list) == 0 && s.frontarrAddr() == "" {
		b.WriteString(`<p>No Frontarr is asking right now. In Frontarr, open Connections and choose Pair, or look for it from here.</p>`)
	}
	for _, a := range list {
		fmt.Fprintf(&b, `<section style="margin:20px 0;padding:16px;border:1px solid #8884;border-radius:10px"><p><b>%s</b> at %s wants to pair.</p><p>Check that Frontarr shows the code <b style="font-size:1.4em;letter-spacing:.15em">%s</b>.</p>`+
			`<form method="post" action="/frontarr/pair/%s/allow" style="display:inline"><button>Allow</button></form> `+
			`<form method="post" action="/frontarr/pair/%s/deny" style="display:inline"><button class="ghost">Deny</button></form></section>`,
			html.EscapeString(a.Name), html.EscapeString(a.URL), a.Code, a.ID, a.ID)
	}
	b.WriteString(s.frontarrFindPart(r))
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
	err := s.pairAllow(r.Context(), a)
	pairing.Unlock()
	if err != nil {
		s.fail(w, err)
		return
	}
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

// The one set of *arr apps. They are kept here; a paired Frontarr reads them
// with its key and hands over any it has that this app doesn't.

var sharedArrKinds = map[string]string{"sonarr": "SONARR", "radarr": "RADARR", "whisparr": "WHISPARR", "lidarr": "LIDARR", "readarr": "READARR", "mylar": "MYLAR", "prowlarr": "PROWLARR", "bazarr": "BAZARR"}

// multiArr: the apps that can have up to nine copies (SONARR_2_URL and on).
func multiArr(kind string) bool { return kind == "sonarr" || kind == "radarr" || kind == "whisparr" }

type sharedArr struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	URL   string `json:"url"`
	Key   string `json:"key"`
	Adult bool   `json:"adult,omitempty"`
	Slot  string `json:"slot"` // where it's kept here, e.g. RADARR or RADARR_2
}

func sharedArrs() []sharedArr {
	out := []sharedArr{}
	for _, k := range []string{"sonarr", "radarr", "whisparr", "lidarr", "readarr", "mylar", "prowlarr", "bazarr"} {
		p := sharedArrKinds[k]
		for n := 1; n <= 9; n++ {
			slot := p
			if n > 1 {
				if !multiArr(k) {
					break
				}
				slot += "_" + strconv.Itoa(n)
			}
			u := strings.TrimRight(config.Value(slot+"_URL"), "/")
			if u == "" {
				continue
			}
			name := k
			if n > 1 {
				name += "-" + strconv.Itoa(n)
			}
			if multiArr(k) {
				name = strings.ToLower(config.Value(slot + "_NAME"))
				if name == "" {
					name = k
					if n > 1 {
						name += "-" + strconv.Itoa(n)
					}
				}
			}
			out = append(out, sharedArr{Kind: k, Name: name, URL: u, Key: config.Value(slot + "_API_KEY"), Slot: slot,
				Adult: k == "whisparr" || config.Value(slot+"_ADULT") == "true"})
		}
	}
	return out
}

func (s *Server) sharedArrList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"apps": sharedArrs()})
}

// sharedArrSave keeps one app's address and key. Without "replace" it only
// fills in an app that isn't set up here yet, so nothing set here is lost.
func (s *Server) sharedArrSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind, URL, Key, Slot string
		Replace              bool
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p, ok := sharedArrKinds[in.Kind]
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if !ok || err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.TrimSpace(in.Key) == "" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	addr, key := strings.TrimRight(u.String(), "/"), strings.TrimSpace(in.Key)
	slot := ""         // the settings prefix to write, e.g. RADARR_ or RADARR_2_
	if in.Slot != "" { // one exact copy, as listed by sharedArrs
		ok := in.Slot == p
		if n, err := strconv.Atoi(strings.TrimPrefix(in.Slot, p+"_")); err == nil && multiArr(in.Kind) && strings.HasPrefix(in.Slot, p+"_") {
			ok = n >= 2 && n <= 9
		}
		if !ok {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		have := strings.TrimRight(config.Value(in.Slot+"_URL"), "/")
		if have == "" || (in.Replace && (have != addr || config.Value(in.Slot+"_API_KEY") != key)) {
			slot = in.Slot + "_"
		}
	} else if multiArr(in.Kind) {
		match, first, free := "", "", ""
		for n := 1; n <= 9 && match == ""; n++ {
			q := p + "_"
			if n > 1 {
				q += strconv.Itoa(n) + "_"
			}
			switch have := strings.TrimRight(config.Value(q+"URL"), "/"); {
			case have == addr:
				match = q
			case have == "":
				if free == "" {
					free = q
				}
			case first == "" && config.Value(q+"ADULT") != "true":
				first = q
			}
		}
		switch {
		case match != "":
			if in.Replace && config.Value(match+"API_KEY") != key {
				slot = match
			}
		case first == "": // none here yet that isn't adult
			slot = free
		case in.Replace:
			slot = first
		}
	} else if in.Replace || config.Value(p+"_URL") == "" {
		slot = p + "_"
	}
	if slot == "" {
		writeJSON(w, map[string]any{"ok": true, "changed": false})
		return
	}
	if err := s.saveSettings(r.Context(), map[string]string{slot + "URL": addr, slot + "API_KEY": key}, nil); err != nil {
		s.fail(w, err)
		return
	}
	if multiArr(in.Kind) {
		s.requestRestart() // the archive and auto-delete read them at start
	}
	writeJSON(w, map[string]any{"ok": true, "changed": true})
}

// frontarrChanged hears from a paired Frontarr that it just changed something
// in Plex, so this app reads it now instead of at its next turn. It only ever
// reads Plex; the scans keep their checkpoints, so nothing counts twice.
func (s *Server) frontarrChanged(w http.ResponseWriter, r *http.Request) {
	var in struct{ User, Key, What string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	switch in.What {
	case "watched":
		s.eng.WatchScanSoon()
	case "rating":
		if in.Key == "" || in.User == "" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		user, key := in.User, in.Key
		go func() {
			ctx, cancel := context.WithTimeout(s.eng.Context(), time.Minute)
			defer cancel()
			if err := s.eng.RatingFromPlex(ctx, user, key); err != nil {
				s.log.Warn("rating from Frontarr", "err", err)
			}
		}()
	default:
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// frontarrFindPart looks for Frontarr on the network when asked, and offers
// Pair for each one found or for a typed address.
func (s *Server) frontarrFindPart(r *http.Request) string {
	var b strings.Builder
	title := "Look for Frontarr"
	if s.frontarrAddr() != "" {
		title = "Pair again, or with another Frontarr"
	}
	b.WriteString(`<section style="margin:20px 0"><h2>` + title + `</h2>`)
	pair := func(addr, label string) {
		fmt.Fprintf(&b, `<form method="post" action="/frontarr/invite" style="margin:8px 0"><input type="hidden" name="url" value="%s">%s <button>Pair</button></form>`, html.EscapeString(addr), label)
	}
	if r.URL.Query().Get("find") != "" {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		found := findFrontarr(ctx, host, frontarrLooksQuick)
		cancel()
		if len(found) == 0 {
			b.WriteString(`<p class="muted">No Frontarr answered on this network. Type its address below.</p>`)
		}
		for _, u := range found {
			pair(u, "Found Frontarr at <b>"+html.EscapeString(u)+"</b>")
		}
	} else {
		b.WriteString(`<form method="get" action="/frontarr/pair"><input type="hidden" name="find" value="1"><button>Look on the network</button></form>`)
	}
	b.WriteString(`<form method="post" action="/frontarr/invite" style="margin:12px 0"><input name="url" type="url" placeholder="http://192.168.1.20:8788" style="min-width:260px"> <button class="ghost">Pair with this address</button></form>`)
	b.WriteString(`<p class="muted">Pair opens Frontarr; sign in there as its owner and it pairs by itself.</p></section>`)
	return b.String()
}
