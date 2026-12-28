package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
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
	to := s.frontarrAddrFor(r)
	if key := q.Get("key"); key != "" { // a title page knows Plex's key already
		if !plexKey.MatchString(key) {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, to+"/#/title/"+key, http.StatusFound)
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
	http.Redirect(w, r, to+"/#/title/"+url.PathEscape(hits[0].RatingKey), http.StatusFound)
}

// ---- pairing with Frontarr, without copying keys ----
//
// Frontarr finds this app on the network and asks to pair. The request waits
// here (10 minutes) until the admin allows it on /frontarr/pair; then this
// app makes an API key named "Frontarr", hands it over once, and keeps
// Frontarr's address for the Play in Frontarr links.

type pairAsk struct {
	ID, Name, URL, Away, Code, secret, key string
	At                                     time.Time
	State                                  string // waiting, allowed, denied, taken
	token                                  string
}

var pairing = struct {
	sync.Mutex
	asks  map[string]*pairAsk
	url   string // Frontarr's home address once paired, before a restart reads it from settings
	away  string // its away (web) address, if it has one
	key   string // and the key it gave
	using string // "home" or "away": the one that answered last
}{asks: map[string]*pairAsk{}}

// frontarrAddr is Frontarr's home address, or its away address when it has
// no home one. Empty when not paired.
func (s *Server) frontarrAddr() string {
	if h := s.frontarrHome(); h != "" {
		return h
	}
	return s.frontarrAway()
}

func (s *Server) frontarrHome() string {
	pairing.Lock()
	defer pairing.Unlock()
	if pairing.url != "" {
		return pairing.url
	}
	if v := strings.TrimRight(config.Value("FRONTARR_URL"), "/"); v != "" {
		return v
	}
	return s.cfg.FrontarrURL
}

func (s *Server) frontarrAway() string {
	pairing.Lock()
	defer pairing.Unlock()
	if pairing.away != "" {
		return pairing.away
	}
	return strings.TrimRight(config.Value("FRONTARR_AWAY_URL"), "/")
}

// frontarrAddrFor is the address to send a person's browser to: the away one
// when they aren't on the home network and there is one.
func (s *Server) frontarrAddrFor(r *http.Request) string {
	home, away := s.frontarrHome(), s.frontarrAway()
	if away != "" && (home == "" || !onPrivateNet(s.clientIP(r))) {
		return away
	}
	return home
}

func onPrivateNet(ip string) bool {
	a := net.ParseIP(ip)
	return a != nil && (a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast())
}

// webAddress checks an address typed or handed over: http or https, a host,
// nothing else. Empty stays empty.
func webAddress(v string) (string, bool) {
	v = strings.TrimRight(strings.TrimSpace(v), "/")
	if v == "" {
		return "", true
	}
	if !strings.Contains(v, "://") {
		v = "http://" + v
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	return v, true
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
	away, ok := webAddress(in.Away)
	if !ok {
		away = ""
	}
	a := &pairAsk{ID: auth.Token(8), Name: in.Name, URL: strings.TrimRight(in.URL, "/"), Away: away, Code: in.Code, secret: store.HashSecret(in.Secret), key: in.Key, At: time.Now(), State: "waiting"}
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
	if a.Away != "" && a.Away != a.URL {
		pairing.away, set["FRONTARR_AWAY_URL"] = a.Away, a.Away
	}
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
		if away := s.ownAway(); away != "" {
			out["away"] = away // this app's own away address, for Frontarr to keep
		}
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
	w.Header().Set("Cache-Control", "no-store")
	var b strings.Builder
	if a := s.frontarrAddr(); a != "" {
		if r.URL.Query().Get("refind") != "" {
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			if s.frontarrRefind(ctx, true) == "" {
				b.WriteString(`<p class="muted">Frontarr's home address is right, or no other Frontarr that takes the key was found.</p>`)
			}
			cancel()
		}
		now := s.frontarrNow(r.Context())
		b.WriteString(s.frontarrAddrPart())
		b.WriteString(frontarrMovePart())
		b.WriteString(now)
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
	s.render(w, "frontarr", M{"Title": "Frontarr", "Nav": "frontarr", "Flash": takeFlash(w, r), "Body": template.HTML(b.String())})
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
// It tries the home address first and the away one when home doesn't answer;
// either working is fine and says nothing.
func (s *Server) frontarrGet(ctx context.Context, path string, out any) error {
	home, away, key := s.frontarrHome(), s.frontarrAway(), s.frontarrKey()
	if (home == "" && away == "") || key == "" {
		return fmt.Errorf("not paired")
	}
	var err error
	for _, at := range []struct{ name, addr string }{{"home", home}, {"away", away}} {
		if at.addr == "" {
			continue
		}
		if err = frontarrGetAt(ctx, at.addr, key, path, out); err == nil {
			pairing.Lock()
			pairing.using = at.name
			pairing.Unlock()
			return nil
		}
	}
	return err
}

func frontarrGetAt(ctx context.Context, addr, key, path string, out any) error {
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
// Every app can; Sonarr, Radarr and Whisparr are also read here at start.
func multiArr(kind string) bool { _, ok := sharedArrKinds[kind]; return ok }

// readAtStart: the apps the archive and auto-delete read when this app starts.
func readAtStart(kind string) bool { return kind == "sonarr" || kind == "radarr" || kind == "whisparr" }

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

// sharedArrList lists the apps. With keys=0 the keys are left out: Frontarr
// then uses each app through /api/frontarr/arr ("proxy" says it can).
func (s *Server) sharedArrList(w http.ResponseWriter, r *http.Request) {
	l := sharedArrs()
	if r.URL.Query().Get("keys") == "0" {
		for i := range l {
			l[i].Key = ""
		}
	}
	writeJSON(w, map[string]any{"apps": l, "proxy": true})
}

// sharedArrSave keeps one app's address and key. Without "replace" it only
// fills in an app that isn't set up here yet, so nothing set here is lost.
func (s *Server) sharedArrSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind, URL, Key, Slot, Name string
		Replace, Remove            bool
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p, ok := sharedArrKinds[in.Kind]
	if ok && in.Slot != "" && (in.Remove || in.Name != "" || in.Key == "") {
		if s.sharedArrEdit(w, r, in.Kind, p, in.Slot, in.URL, in.Key, in.Name, in.Remove) {
			return
		}
	}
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
		if have == "" || (in.Replace && (have != addr || config.Value(in.Slot+"_API_KEY") != key || strings.TrimSpace(in.Name) != "")) {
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
	ch := map[string]string{slot + "URL": addr, slot + "API_KEY": key}
	if n := strings.ToLower(strings.TrimSpace(in.Name)); n != "" {
		ch[slot+"NAME"] = n
	}
	if err := s.saveSettings(r.Context(), ch, nil); err != nil {
		s.fail(w, err)
		return
	}
	if readAtStart(in.Kind) {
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

// tellFrontarrRated tells a paired Frontarr that the owner's rating of a title
// changed in Plex, so its open pages show it now and not at its next look, up
// to two minutes later. Other people's come with that look. An older Frontarr
// doesn't know the question; nothing is lost by asking.
func (s *Server) tellFrontarrRated(_ string, owner bool, ratingKey string) {
	home, away, key := s.frontarrHome(), s.frontarrAway(), s.frontarrKey()
	if !owner || key == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(s.eng.Context(), 15*time.Second)
		defer cancel()
		body, _ := json.Marshal(map[string]string{"key": ratingKey, "what": "rating"})
		for _, addr := range []string{home, away} {
			if addr == "" {
				continue
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, addr+"/api/changed", bytes.NewReader(body))
			if err != nil {
				continue
			}
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Content-Type", "application/json")
			resp, err := frontarrClient.Do(req)
			if err != nil {
				continue // the other address, then its own next look
			}
			resp.Body.Close()
			return
		}
	}()
}

// frontarrAddrPart shows Frontarr's home and away addresses, which one
// answered last, and a form to change them.
func (s *Server) frontarrAddrPart() string {
	home, away := s.frontarrHome(), s.frontarrAway()
	pairing.Lock()
	using := pairing.using
	pairing.Unlock()
	link := func(a string) string {
		if a == "" {
			return `<span class="muted">not set</span>`
		}
		return `<a href="` + html.EscapeString(a) + `" target="_blank" rel="noopener">` + html.EscapeString(a) + `</a>`
	}
	inUse := func(n string) string {
		if using == n {
			return ` <span class="muted">(in use)</span>`
		}
		return ""
	}
	var b strings.Builder
	b.WriteString(`<p>Paired with Frontarr.<br>Home: ` + link(home) + inUse("home") + `<br>Away: ` + link(away) + inUse("away") + `</p>`)
	b.WriteString(`<details><summary class="muted">Change addresses</summary><form method="post" action="/frontarr/addresses" style="margin:10px 0">` +
		`<p><label>Home address<br><input name="home" type="url" value="` + html.EscapeString(home) + `" placeholder="http://192.168.1.20:8788" style="min-width:300px"></label></p>` +
		`<p><label>Away address (optional)<br><input name="away" type="url" value="` + html.EscapeString(away) + `" placeholder="https://frontarr.example.com" style="min-width:300px"></label></p>` +
		`<p class="muted">Home is tried first; when it doesn't answer, away is used. If Frontarr moves, this app finds it again by itself (checked every 15 minutes).</p><button>Save</button></form>` +
		`<form method="get" action="/frontarr/pair"><input type="hidden" name="refind" value="1"><button class="ghost">Find Frontarr again now</button></form></details>`)
	return b.String()
}

// frontarrAddresses saves Frontarr's home and away addresses typed here.
func (s *Server) frontarrAddresses(w http.ResponseWriter, r *http.Request) {
	home, ok1 := webAddress(r.FormValue("home"))
	away, ok2 := webAddress(r.FormValue("away"))
	if !ok1 || !ok2 || (home == "" && away == "") {
		s.flash(w, r, "/frontarr/pair", "Give a home or away address starting with http:// or https://.")
		return
	}
	pairing.Lock()
	pairing.url, pairing.away = home, away
	pairing.Unlock()
	set, remove := map[string]string{}, []string{}
	for k, v := range map[string]string{"FRONTARR_URL": home, "FRONTARR_AWAY_URL": away} {
		if v == "" {
			remove = append(remove, k)
		} else {
			set[k] = v
		}
	}
	if err := s.saveSettings(r.Context(), set, remove); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/frontarr/pair", "Frontarr's addresses saved.")
}

// ownAway is this app's own away address: the public address, when it isn't
// on the home network.
func (s *Server) ownAway() string {
	u, err := url.Parse(s.cfg.BaseURL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && (ip.IsPrivate() || ip.IsLoopback()) {
		return ""
	}
	if strings.HasSuffix(u.Hostname(), ".local") || !strings.Contains(u.Hostname(), ".") {
		return ""
	}
	return strings.TrimRight(s.cfg.BaseURL, "/")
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
	b.WriteString(`<form method="post" action="/frontarr/invite" style="margin:12px 0"><input name="url" type="url" aria-label="Frontarr address" placeholder="http://192.168.1.20:8788" style="min-width:260px"> <button class="ghost">Pair with this address</button></form>`)
	b.WriteString(`<p class="muted">Pair opens Frontarr; sign in there as its owner and it pairs by itself.</p></section>`)
	return b.String()
}

// frontarrSelfAddresses hears Frontarr's own home and away addresses from
// Frontarr (with the key this app gave it). An away address is kept as given;
// a new home address only once it answers as the same Frontarr.
func (s *Server) frontarrSelfAddresses(w http.ResponseWriter, r *http.Request) {
	var in struct{ Home, Away string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	home, ok1 := webAddress(in.Home)
	away, ok2 := webAddress(in.Away)
	if !ok1 || !ok2 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	set := map[string]string{}
	if away != "" && away != s.frontarrAway() {
		set["FRONTARR_AWAY_URL"] = away
	}
	was := s.frontarrHome()
	if home != "" && home != was && s.frontarrIsOurs(r.Context(), home) {
		set["FRONTARR_URL"] = home
		s.noteFrontarrMove(was, home)
	}
	if len(set) > 0 {
		pairing.Lock()
		if v, ok := set["FRONTARR_URL"]; ok {
			pairing.url = v
		}
		if v, ok := set["FRONTARR_AWAY_URL"]; ok {
			pairing.away = v
		}
		pairing.Unlock()
		if err := s.saveSettings(r.Context(), set, nil); err != nil {
			s.fail(w, err)
			return
		}
		s.log.Info("Frontarr gave its addresses", "home", set["FRONTARR_URL"], "away", set["FRONTARR_AWAY_URL"])
	}
	writeJSON(w, M{"ok": true, "home": s.frontarrHome(), "away": s.frontarrAway()})
}

// frontarrOwnAddresses tells Frontarr this app's own addresses, as far as it
// knows them: the private one (if set) and the public one when it's away.
func (s *Server) frontarrOwnAddresses(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, M{"home": strings.TrimRight(s.cfg.PrivateURL, "/"), "away": s.ownAway()})
}

// frontarrIsOurs says whether the Frontarr at addr takes the key it gave.
func (s *Server) frontarrIsOurs(ctx context.Context, addr string) bool {
	var me struct {
		SignedIn bool `json:"signedIn"`
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return frontarrGetAt(ctx, addr, s.frontarrKey(), "/api/me", &me) == nil && me.SignedIn
}
