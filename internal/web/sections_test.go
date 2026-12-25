package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// signedIn is a client signed in as admin on a server with a password.
func signedIn(t *testing.T, h http.Handler, ip string) *client {
	t.Helper()
	c := newClient(t, h, ip)
	if w := c.form("/login", url.Values{"username": {"admin"}, "password": {"s3cret"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("login: %d", w.Code)
	}
	return c
}

// hideForm is an Appearance save showing every section except hide.
func hideForm(hide ...string) url.Values {
	v := url.Values{"sections_form": {"1"}}
	off := map[string]bool{}
	for _, k := range hide {
		off[k] = true
	}
	for _, sec := range sections {
		if !off[sec.Key] {
			v.Add("show", sec.Key)
		}
	}
	return v
}

func pageJSON(t *testing.T, c *client, path string) map[string]any {
	t.Helper()
	w := c.do("GET", path, nil, map[string]string{"Accept": "application/json"})
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: not JSON (%d): %s", path, w.Code, w.Body.String()[:min(w.Body.Len(), 300)])
	}
	return out
}

// navHas: the menu bar links to path, in the bar itself or under its More.
func navHas(body, path string) bool {
	nav := body[strings.Index(body, `<nav class="watchnav"`):]
	nav = nav[:strings.Index(nav, `<form class="navsearch`)]
	return strings.Contains(nav, `href="`+path+`"`)
}

func TestCleanHidden(t *testing.T) {
	got := cleanHidden([]string{"games", "nope", "watchlist", "games", "home", "history"})
	if strings.Join(got, ",") != "watchlist,games" {
		t.Fatalf("cleanHidden = %v", got)
	}
	if cleanHidden(nil) != nil || (Theme{Hidden: []string{"x"}}).normalize().Hidden != nil {
		t.Fatal("unknown keys should leave nothing hidden")
	}
	if p, _ := parseTheme(`{"hidden":["comics","bogus"]}`); strings.Join(p.Hidden, ",") != "comics" {
		t.Fatalf("theme file hidden = %v", p.Hidden)
	}
	if b, _ := json.Marshal(defaultTheme()); strings.Contains(string(b), "hidden") {
		t.Fatalf("nothing hidden should leave the field out of theme files: %s", b)
	}
}

// The setting follows the sign-in; the everyone box makes it the site's.
func TestSectionsPerSignInAndEveryone(t *testing.T) {
	h, st := newTestServer(t, "s3cret")
	me := signedIn(t, h, "10.1.0.1")
	if w := me.form("/appearance", hideForm("games", "watchlist")); w.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if raw, _ := st.GetKV(t.Context(), themeUserPrefix+"admin"); !strings.Contains(raw, `"hidden":["watchlist","games"]`) {
		t.Fatalf("not saved to the sign-in: %q", raw)
	}
	other := signedIn(t, h, "10.1.0.2") // same person, another device
	body := other.get("/history").Body.String()
	if navHas(body, "/games") || navHas(body, "/watchlist") || !navHas(body, "/books") {
		t.Fatal("hidden sections didn't follow the sign-in")
	}
	// The site's look (signed out: the app manifest) is untouched.
	anon := newClient(t, h, "10.1.0.3")
	if m := anon.get("/manifest.webmanifest").Body.String(); !strings.Contains(m, `"/watchlist"`) {
		t.Fatalf("site default changed without the everyone box: %s", m)
	}
	if m := me.get("/manifest.webmanifest").Body.String(); strings.Contains(m, `"/watchlist"`) {
		t.Fatalf("own manifest still offers the hidden watchlist: %s", m)
	}
	v := hideForm("calendar")
	v.Set("everyone", "1")
	me.form("/appearance", v)
	if m := anon.get("/manifest.webmanifest").Body.String(); strings.Contains(m, `"/calendar"`) || !strings.Contains(m, `"/watchlist"`) {
		t.Fatalf("everyone box didn't make it the site default: %s", m)
	}
	if raw, _ := st.GetKV(t.Context(), themeKey); !strings.Contains(raw, `"hidden":["calendar"]`) {
		t.Fatalf("site theme: %q", raw)
	}
}

// A post without the Sections marker never changes what is hidden.
func TestSectionsMarkerGuard(t *testing.T) {
	h, _ := newTestServer(t, "s3cret")
	me := signedIn(t, h, "10.1.1.1")
	me.form("/appearance", hideForm("comics"))
	me.form("/appearance", url.Values{"mode": {"dark"}}) // no sections_form: no boxes at all
	body := me.get("/history").Body.String()
	if navHas(body, "/comics") || !navHas(body, "/games") {
		t.Fatal("a post without the marker changed the hidden sections")
	}
	// With the marker and no boxes ticked, everything hides, on purpose.
	me.form("/appearance", url.Values{"sections_form": {"1"}})
	body = me.get("/history").Body.String()
	for _, sec := range sections {
		if navHas(body, sec.Path) {
			t.Fatalf("%s still in the menu", sec.Key)
		}
	}
	if !navHas(body, "/") || !navHas(body, "/history") {
		t.Fatal("Home and History must always stay")
	}
}

// Each section leaves the menu, and its own page says it's hidden with a
// way back.
func TestSectionsMenuAndDirectAddress(t *testing.T) {
	h, _ := newTestServer(t, "")
	c := newClient(t, h, "10.1.2.1")
	for _, sec := range sections {
		c.form("/appearance", hideForm(sec.Key))
		body := c.get("/history").Body.String()
		if navHas(body, sec.Path) {
			t.Errorf("%s: still in the menu", sec.Key)
		}
		for _, o := range sections {
			if o.Key != sec.Key && !navHas(body, o.Path) {
				t.Errorf("hiding %s also hid %s", sec.Key, o.Key)
			}
		}
		if !strings.Contains(body, `data-hide="`+sec.Key+` "`) {
			t.Errorf("%s: shortcuts can't see it's hidden", sec.Key)
		}
		w := c.get(sec.Path)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "This section is hidden") || !strings.Contains(w.Body.String(), `/appearance#sections`) {
			t.Errorf("%s: direct address %d lacks the hidden note", sec.Key, w.Code)
		}
	}
	c.form("/appearance", hideForm())
	if w := c.get("/books"); strings.Contains(w.Body.String(), "This section is hidden") || !strings.Contains(w.Body.String(), "Hide this section") {
		t.Error("a shown section should offer Hide, not the hidden note")
	}
}

// The one-click Hide/Show on a section's page, and the shortcuts panel.
func TestSectionsToggle(t *testing.T) {
	h, _ := newTestServer(t, "s3cret")
	me := signedIn(t, h, "10.1.3.1")
	w := me.do("POST", "/sections", strings.NewReader("key=games&hide=1&back=/games"), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/games" {
		t.Fatalf("hide: %d %s", w.Code, w.Header().Get("Location"))
	}
	if body := me.get("/games").Body.String(); !strings.Contains(body, "show Games again") || navHas(body, "/games") {
		t.Fatal("games should be hidden with a Show button")
	}
	// The panel's tick boxes, as JSON.
	v := hideForm("comics")
	w = me.do("POST", "/sections", strings.NewReader(v.Encode()), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Accept": "application/json"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"hidden":["comics"]`) {
		t.Fatalf("panel save: %d %s", w.Code, w.Body)
	}
	if body := me.get("/").Body.String(); !strings.Contains(body, `id="bt-sections"`) || !strings.Contains(body, `value="comics" >`) {
		t.Fatal("shortcuts panel editor missing or wrong")
	}
	if w := me.form("/sections", url.Values{"key": {"history"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("history can't be hidden: %d", w.Code)
	}
}

// Home: the cards of hidden sections go, from the page and the gallery.
func TestSectionsHomeCards(t *testing.T) {
	h, st := newTestServer(t, "")
	ctx := t.Context()
	// Every card on Home.
	var all []HomeSection
	for _, d := range homeDefaults() {
		d.Hidden = false
		all = append(all, d)
	}
	b, _ := json.Marshal(all)
	st.SetKV(ctx, homeLayoutKey, string(b))
	for _, it := range []store.ShelfItem{{MediaType: "game", Source: "steam", ExtKey: "g1", Title: "Portal"}, {MediaType: "book", Source: "abs", ExtKey: "b1", Title: "Dune"}} {
		if _, err := st.UpsertShelfItem(ctx, &it); err != nil {
			t.Fatal(err)
		}
	}
	c := newClient(t, h, "10.1.4.1")
	cards := map[string]string{"pick": "watchlist", "week": "calendar", "foryou": "recs", "added": "library"}
	for id, sec := range cards {
		c.form("/appearance", hideForm(sec))
		body := c.get("/").Body.String()
		if homeItem(body, id) != "" {
			t.Errorf("%s hidden but its %s card is on Home", sec, id)
		}
		for other := range cards {
			if other != id && homeItem(body, other) == "" {
				t.Errorf("hiding %s also took %s off Home", sec, other)
			}
		}
		if ids := pageJSON(t, c, "/")["Home"]; strings.Contains(mustJSON(ids), `"`+id+`"`) {
			t.Errorf("%s card still in page JSON", id)
		}
	}
	c.form("/appearance", hideForm("calendar"))
	if strings.Contains(c.get("/").Body.String(), `class="upnext"`) {
		t.Error("Coming soon (calendar) still in Continue watching")
	}
	c.form("/appearance", hideForm("games"))
	body := c.get("/").Body.String()
	if homeItem(body, "shelf") == "" || strings.Contains(body, `href="/games"`) || !strings.Contains(body, `data-title="Books totals"`) {
		t.Error("with games hidden, the shelf card should be books only")
	}
	c.form("/appearance", hideForm("games", "books"))
	body = c.get("/").Body.String()
	if homeItem(body, "shelf") != "" || homeItem(body, "shelfrecent") != "" {
		t.Error("books and games both hidden: their cards should go")
	}
	if j := pageJSON(t, c, "/"); mustJSON(j["Hidden"]) != `["books","games"]` {
		t.Errorf("page JSON Hidden = %v", j["Hidden"])
	}
}

// Search and suggestions leave out books, games and comics when hidden;
// watchlist buttons go with the watchlist.
func TestSectionsSearch(t *testing.T) {
	h, st := newTestServer(t, "")
	ctx := t.Context()
	for _, it := range []store.ShelfItem{{MediaType: "game", Source: "steam", ExtKey: "g1", Title: "Portal"}, {MediaType: "book", Source: "abs", ExtKey: "b1", Title: "Portal Tales"}} {
		if _, err := st.UpsertShelfItem(ctx, &it); err != nil {
			t.Fatal(err)
		}
	}
	c := newClient(t, h, "10.1.5.1")
	find := func() (page, suggest string) {
		return c.get("/search?q=Portal").Body.String(), c.do("GET", "/api/search?q=Portal", nil, nil).Body.String()
	}
	page, sug := find()
	if !strings.Contains(page, "Portal Tales") || !strings.Contains(sug, `"game"`) {
		t.Fatalf("both should show before hiding:\n%s\n%s", page, sug)
	}
	c.form("/appearance", hideForm("games"))
	page, sug = find()
	if strings.Contains(sug, `"game"`) || !strings.Contains(sug, "Portal Tales") || !strings.Contains(page, "<h2>Books") {
		t.Fatalf("games hidden:\n%s", sug)
	}
	c.form("/appearance", hideForm("books"))
	if _, sug = find(); strings.Contains(sug, "Portal Tales") || !strings.Contains(sug, `"game"`) {
		t.Fatalf("books hidden:\n%s", sug)
	}
	if j := pageJSON(t, c, "/search?q=Portal"); strings.Contains(mustJSON(j["Groups"]), "Portal Tales") {
		t.Fatal("page JSON search still has the hidden book")
	}
	c.form("/appearance", hideForm("watchlist"))
	if page := c.get("/search?q=zzz").Body.String(); strings.Contains(page, "/watchlist/add") {
		t.Fatal("watchlist hidden but search still offers to add to it")
	}
}

// The apps' view: /api/sections, /api/me and every page's JSON.
func TestSectionsAPI(t *testing.T) {
	h, _ := newTestServer(t, "s3cret")
	if w := newClient(t, h, "10.1.6.9").do("GET", "/api/sections", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("signed out should be refused: %d", w.Code)
	}
	me := signedIn(t, h, "10.1.6.1")
	me.form("/appearance", hideForm("streaming", "comics"))
	var got struct {
		Hidden   []string `json:"hidden"`
		Sections []struct {
			Key, Label, Path string
			Hidden           bool
		} `json:"sections"`
	}
	w := me.do("GET", "/api/sections", nil, nil)
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || strings.Join(got.Hidden, ",") != "streaming,comics" || len(got.Sections) != len(sections) {
		t.Fatalf("api/sections: %s", w.Body)
	}
	for _, s := range got.Sections {
		if s.Hidden != (s.Key == "streaming" || s.Key == "comics") || s.Path == "" || s.Label == "" {
			t.Fatalf("row %+v", s)
		}
	}
	if b := me.do("GET", "/api/me", nil, nil).Body.String(); !strings.Contains(b, `"hidden":["streaming","comics"]`) {
		t.Fatalf("api/me: %s", b)
	}
	if j := pageJSON(t, me, "/watchlist"); mustJSON(j["Hidden"]) != `["streaming","comics"]` {
		t.Fatalf("page JSON Hidden = %v", j["Hidden"])
	}
	me.form("/appearance", hideForm())
	if b := me.do("GET", "/api/sections", nil, nil).Body.String(); !strings.Contains(b, `"hidden":[]`) {
		t.Fatalf("nothing hidden should be [] not null: %s", b)
	}
}

// Keyboard shortcuts read data-hide and drop the hidden sections' keys.
func TestSectionsShortcutsScript(t *testing.T) {
	js, err := assets.ReadFile("static/shortcuts.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`document.body.dataset.hide`, `w: "watchlist", c: "calendar", f: "recs"`, `delete go[k]`, `[data-key=h]`, `bt-sections`} {
		if !strings.Contains(string(js), want) {
			t.Errorf("shortcuts.js lacks %q", want)
		}
	}
}
