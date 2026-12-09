package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestSanitizeCSS(t *testing.T) {
	for _, tc := range []struct{ in, mustNot, must string }{
		{"body{color:red}</style><script>alert(1)</script>", "</", `\3c /style`},
		{"</STYLE ><img src=x onerror=alert(1)>", "<", `\3c /STYLE`},
		{"a{}<!-- hi -->", "<!", `\3c !--`},
		{`.x::before{content:"<b>"}`, "<b", `content:"\3c b>"`},
		{"@media (width < 600px) { .a { color: red } }", `\3c`, "(width < 600px)"},
		{"a{}\x00b{}", "\x00", "a{}b{}"},
		{"a{}<", `\3c`, "a{}<"},
	} {
		got := sanitizeCSS(tc.in)
		if strings.Contains(got, tc.mustNot) || !strings.Contains(got, tc.must) {
			t.Errorf("sanitizeCSS(%q) = %q, want %q and no %q", tc.in, got, tc.must, tc.mustNot)
		}
	}
	if got := sanitizeCSS(strings.Repeat("a", maxCustomCSS+100)); len(got) != maxCustomCSS {
		t.Errorf("long CSS kept %d bytes, want %d", len(got), maxCustomCSS)
	}
	// Whatever goes in, no tag can start inside the stylesheet.
	tag := regexp.MustCompile(`<[A-Za-z/!?]`)
	for _, in := range []string{"<<script>", "<\x00/style>", "< /style>", "<\u00a0script"} {
		if got := sanitizeCSS(in); tag.MatchString(got) {
			t.Errorf("sanitizeCSS(%q) = %q still holds a tag", in, got)
		}
	}
}

func TestThemeNormalize(t *testing.T) {
	got := Theme{Mode: "purple", Accent: "#ABC", Bg: "red; } body { x", Ink: "#12345", Corners: 99, Font: "comic", Size: "huge"}.normalize()
	want := Theme{Mode: "auto", Accent: "#aabbcc", Corners: 24, Font: "system", Size: "normal"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalize = %+v, want %+v", got, want)
	}
	if css := themeVarsCSS(defaultTheme()); css != "" {
		t.Fatalf("the standard look should add no variables, got %q", css)
	}
	css := themeVarsCSS(Theme{Accent: "#fde047", Bg: "#0f172a", Corners: 0, Font: "serif", Size: "large"})
	for _, s := range []string{"--accent: #fde047;", "--accent-ink: #1c1c1a;", "--bg: #0f172a;", "color-scheme: dark;", "--r-l: 0px;", "--font: ui-serif", "--fs: 16.5px;", "--muted: color-mix("} {
		if !strings.Contains(css, s) {
			t.Errorf("theme CSS lacks %q:\n%s", s, css)
		}
	}
	if p, err := parseTheme(`{"accent":"#0369a1"}`); err != nil || p.Accent != "#0369a1" || p.Corners != defaultCorners || p.Mode != "auto" {
		t.Fatalf("partial theme file: %+v %v", p, err)
	}
	if _, err := parseTheme(`not json`); err == nil {
		t.Fatal("bad theme file should fail")
	}
	for _, p := range themePresets() {
		if !reflect.DeepEqual(p, p.normalize()) {
			t.Errorf("preset %q is not normalized", p.Name)
		}
	}
}

func TestAppearanceSaveLoad(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.9")

	// Before anything is saved: no theme link, page shows the escape note.
	w := c.get("/appearance")
	if w.Code != 200 {
		t.Fatalf("appearance page: %d", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(body, `id="bt-theme"`) || !strings.Contains(body, "?nocss=1") || strings.Contains(body, "ZgotmplZ") {
		t.Fatalf("fresh appearance page is off:\n%s", body)
	}
	if w := c.get("/settings"); !strings.Contains(w.Body.String(), `href="/appearance"`) {
		t.Fatal("settings should link to Appearance")
	}

	w = c.form("/appearance", url.Values{
		"mode": {"dark"}, "accent": {"custom"}, "accent_custom": {"#123456"}, "background": {"#0f172a"},
		"text": {""}, "cards": {"bogus"}, "corners": {"4"}, "font": {"rounded"}, "size": {"large"},
		"css_site": {".panel{border-width:2px}</style><script>x()</script>"}, "css_user": {"body{letter-spacing:.01em}"},
	})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}

	// Stored in the KV store, already cleaned.
	raw, _ := st.GetKV(t.Context(), themeKey)
	saved, err := parseTheme(raw)
	if err != nil || saved.Mode != "dark" || saved.Accent != "#123456" || saved.Bg != "#0f172a" || saved.Panel != "" || saved.Corners != 4 || saved.Font != "rounded" || saved.Size != "large" {
		t.Fatalf("saved theme: %+v %v", saved, err)
	}
	if site, _ := st.GetKV(t.Context(), themeSiteCSSKey); strings.Contains(site, "<") {
		t.Fatalf("site CSS saved unsanitised: %q", site)
	}

	// Every page links the stylesheet and forces dark.
	w = c.get("/history")
	body = w.Body.String()
	m := regexp.MustCompile(`<link rel="stylesheet" href="(/theme\.css\?v=[^"]+)" id="bt-theme">`).FindStringSubmatch(body)
	if m == nil || !strings.Contains(body, `<html lang="en" data-mode="dark">`) {
		t.Fatalf("page lacks theme:\n%s", body[:min(len(body), 1500)])
	}
	if !strings.Contains(c.get("/appearance").Body.String(), "Saved.") {
		t.Fatal("save should say so")
	}

	css := c.get(m[1])
	if ct := css.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/css") {
		t.Fatalf("theme.css type %q", ct)
	}
	if !strings.Contains(css.Header().Get("Cache-Control"), "max-age") {
		t.Fatal("versioned theme.css should be cached")
	}
	out := css.Body.String()
	for _, s := range []string{"--accent: #123456;", "--r-l: 4px;", ".panel{border-width:2px}", `\3c /style>`, "body{letter-spacing:.01em}"} {
		if !strings.Contains(out, s) {
			t.Errorf("theme.css lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "</") {
		t.Fatalf("theme.css can close a tag:\n%s", out)
	}

	// After a restart (no memory cache) it loads back from the database.
	themeStates.Range(func(k, _ any) bool { themeStates.Delete(k); return true })
	if body := c.get("/history").Body.String(); !strings.Contains(body, m[1]) || !strings.Contains(body, `data-mode="dark"`) {
		t.Fatal("theme not reloaded from the database")
	}

	// Preview answers with CSS for the unsaved form and saves nothing.
	w = c.form("/appearance/preview", url.Values{"accent": {"#be185d"}, "css_site": {"a{}<b>"}})
	if !strings.Contains(w.Body.String(), "--accent: #be185d;") || strings.Contains(w.Body.String(), "<b") {
		t.Fatalf("preview: %s", w.Body)
	}
	if raw2, _ := st.GetKV(t.Context(), themeKey); raw2 != raw {
		t.Fatal("preview must not save")
	}

	// Reset (the standard look, saved) removes the forced mode and variables.
	c.form("/appearance", url.Values{"mode": {"auto"}, "corners": {"14"}, "font": {"system"}, "size": {"normal"}})
	body = c.get("/history").Body.String()
	if strings.Contains(body, "data-mode=") {
		t.Fatal("auto should not force a mode")
	}
	m = regexp.MustCompile(`href="(/theme\.css\?v=[^"]+)"`).FindStringSubmatch(body)
	if m == nil || strings.Contains(c.get(m[1]).Body.String(), "--accent") {
		t.Fatal("reset should leave no theme variables")
	}
}

func TestNoCSSEscape(t *testing.T) {
	h, _ := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.10")
	c.form("/appearance", url.Values{"mode": {"light"}, "accent": {"#be185d"}, "css_site": {"body{display:none}"}})

	if body := c.get("/history").Body.String(); !strings.Contains(body, `id="bt-theme"`) {
		t.Fatal("theme should be on without nocss")
	}
	for _, path := range []string{"/history?nocss=1", "/appearance?nocss=1", "/?nocss=true", "/settings?x=1&nocss=1"} {
		w := c.get(path)
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, "/theme.css") || strings.Contains(body, "data-mode=") || !strings.Contains(body, "are off for this page") {
			t.Errorf("%s: theme not turned off (%d)", path, w.Code)
		}
	}
	if body := c.get("/history?nocss=0").Body.String(); !strings.Contains(body, `id="bt-theme"`) {
		t.Fatal("nocss=0 should keep the theme")
	}
}

func TestThemeCSSPerPerson(t *testing.T) {
	h, _ := newTestServer(t, "s3cret")
	c := newClient(t, h, "10.0.0.11")
	if w := c.get("/appearance"); w.Code != http.StatusSeeOther {
		t.Fatalf("appearance is admin-only: %d", w.Code)
	}
	c.form("/login", url.Values{"username": {"admin"}, "password": {"s3cret"}})
	c.form("/appearance", url.Values{"css_site": {"a{color:red}"}, "css_user": {"b{color:blue}"}})
	if out := c.get("/theme.css").Body.String(); !strings.Contains(out, "a{color:red}") || !strings.Contains(out, "b{color:blue}") {
		t.Fatalf("signed in theme.css: %s", out)
	}
	// Signed out: the site's look still applies, the person's CSS doesn't.
	anon := newClient(t, h, "10.0.0.12")
	w := anon.get("/theme.css")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "a{color:red}") || strings.Contains(w.Body.String(), "b{color:blue}") {
		t.Fatalf("signed out theme.css: %d %s", w.Code, w.Body)
	}
	if w := anon.form("/appearance", url.Values{"css_site": {"x{}"}}); w.Code == http.StatusSeeOther && w.Header().Get("Location") == "/appearance" {
		t.Fatal("signed out save must be refused")
	}
}

// A person's look is saved to their sign-in: a new session on another
// device gets it, signed-out pages keep the site's look.
func TestThemeFollowsSignIn(t *testing.T) {
	h, st := newTestServer(t, "s3cret")
	phone := newClient(t, h, "10.0.0.21")
	phone.form("/login", url.Values{"username": {"admin"}, "password": {"s3cret"}})
	if w := phone.form("/appearance", url.Values{"mode": {"dark"}, "accent": {"custom"}, "accent_custom": {"#123456"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	if raw, _ := st.GetKV(t.Context(), themeUserPrefix+"admin"); !strings.Contains(raw, "#123456") {
		t.Fatalf("not saved to the sign-in: %q", raw)
	}
	// Another device, another session, same person.
	laptop := newClient(t, h, "10.0.0.22")
	laptop.form("/login", url.Values{"username": {"admin"}, "password": {"s3cret"}})
	body := laptop.get("/history").Body.String()
	m := regexp.MustCompile(`href="(/theme\.css\?v=[^"]+)" id="bt-theme"`).FindStringSubmatch(body)
	if m == nil || !strings.Contains(body, `data-mode="dark"`) {
		t.Fatalf("second session lacks the person's look:\n%s", body[:min(len(body), 1200)])
	}
	if css := laptop.get(m[1]).Body.String(); !strings.Contains(css, "#123456") {
		t.Fatalf("theme.css lacks the person's accent: %s", css)
	}
	// Signed out: the site's look, which they didn't change.
	if css := newClient(t, h, "10.0.0.23").get("/theme.css").Body.String(); strings.Contains(css, "#123456") {
		t.Fatalf("site look changed without asking: %s", css)
	}
	// Ticking "everyone" makes it the site's look too.
	laptop.form("/appearance", url.Values{"accent": {"custom"}, "accent_custom": {"#654321"}, "everyone": {"1"}})
	if css := newClient(t, h, "10.0.0.24").get("/theme.css").Body.String(); !strings.Contains(css, "#654321") {
		t.Fatalf("everyone box ignored: %s", css)
	}
	if css := phone.get("/theme.css").Body.String(); !strings.Contains(css, "#654321") {
		t.Fatalf("first device didn't pick up the new look: %s", css)
	}
}

// Every ready-made theme is already clean, and the ones with their own
// colours are readable: text on background and cards, the accent on both,
// and button text on the accent.
func TestThemePresetsReadable(t *testing.T) {
	ps := themePresets()
	if len(ps) < 60 {
		t.Fatalf("only %d presets", len(ps))
	}
	// Every preset shows in exactly one group, in order, and no group is empty.
	seen := 0
	for _, sec := range themePresetSections() {
		if len(sec.Cards) == 0 {
			t.Errorf("group %q is empty", sec.Name)
		}
		for _, c := range sec.Cards {
			if c.Index != seen || !reflect.DeepEqual(ps[c.Index], c.Theme) {
				t.Errorf("group %q: card %q has index %d, want %d", sec.Name, c.Name, c.Index, seen)
			}
			seen++
		}
	}
	if seen != len(ps) {
		t.Errorf("groups show %d presets, want all %d", seen, len(ps))
	}
	for _, r := range themePresetRows {
		if !slices.Contains(themePresetGroups, r.group) {
			t.Errorf("preset %q is in unknown group %q", r.name, r.group)
		}
	}
	names := map[string]bool{}
	light, dark := 0, 0
	for _, p := range ps {
		if !reflect.DeepEqual(p, p.normalize()) {
			t.Errorf("preset %q is not normalized", p.Name)
		}
		if p.Name == "" || names[p.Name] {
			t.Errorf("preset name %q empty or repeated", p.Name)
		}
		names[p.Name] = true
		if p.Title != "" {
			t.Errorf("preset %q sets a title; trying it would wipe the person's own", p.Name)
		}
		if p.Bg == "" {
			continue // built-in colours, which follow light and dark
		}
		if p.Ink == "" || p.Panel == "" || p.Accent == "" {
			t.Errorf("preset %q sets a background but not all its colours", p.Name)
			continue
		}
		for _, c := range []struct {
			what, a, b string
			min        float64
		}{
			{"text on background", p.Ink, p.Bg, 4.5},
			{"text on cards", p.Ink, p.Panel, 4.5},
			{"accent on background", p.Accent, p.Bg, 4.5},
			{"accent on cards", p.Accent, p.Panel, 4.5},
			{"button text", accentInk(p.Accent), p.Accent, 4.5},
		} {
			if r := contrast(c.a, c.b); r < c.min {
				t.Errorf("preset %q: %s contrast %.2f, want at least %.1f", p.Name, c.what, r, c.min)
			}
		}
		isDark := luminance(p.Bg) < 0.4
		if (p.Mode == "dark") != isDark {
			t.Errorf("preset %q is %s but its background is not", p.Name, p.Mode)
		}
		if isDark {
			dark++
		} else {
			light++
		}
	}
	if light < 4 || dark < 4 {
		t.Errorf("want a mix of light and dark presets, got %d light, %d dark", light, dark)
	}
	if !names["Matrix"] {
		t.Error("the green-on-black Matrix preset is missing")
	}
}

func TestThemeTitleClean(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		{"  Our Shows  ", "Our Shows"},
		{"Fam\x00ily\n TV\t\x7f", "Family TV"},
		{"evil‮reversed", "evilreversed"},
		{strings.Repeat("é", 50), strings.Repeat("é", maxTitle)},
		{"<b>Tags</b> & stuff", "<b>Tags</b> & stuff"}, // escaped by the templates
	} {
		if got := cleanTitle(tc.in); got != tc.want {
			t.Errorf("cleanTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := (Theme{}).brand(); got != "BackTrackarr" {
		t.Errorf("empty title brand = %q", got)
	}
	if got := (Theme{Title: "\x01 \n"}).brand(); got != "BackTrackarr" {
		t.Errorf("control-only title brand = %q", got)
	}
	if got := (Theme{Title: strings.Repeat("x", 60)}).normalize().Title; len(got) != maxTitle {
		t.Errorf("normalize kept %d characters of the title", len(got))
	}
}

// A theme file, as the page's Download button writes it, loads back with
// its title; the title survives a save and parse too.
func TestThemeFileTitleRoundTrip(t *testing.T) {
	file := `{"backtrackarr_theme":1,"name":"Mine","title":"Family TV","mode":"dark","accent":"#00ff41","background":"#000000","text":"#00ff41","cards":"#031a09","corners":0,"font":"mono","size":"normal","css":"a{}"}`
	got, err := parseTheme(file)
	if err != nil || got.Title != "Family TV" || got.Accent != "#00ff41" || got.Mode != "dark" {
		t.Fatalf("theme file: %+v %v", got, err)
	}
	raw, _ := json.Marshal(got)
	back, err := parseTheme(string(raw))
	if err != nil || !reflect.DeepEqual(back, got) {
		t.Fatalf("round trip: %+v %v, want %+v", back, err, got)
	}
	if long, _ := parseTheme(`{"title":"` + strings.Repeat("y", 99) + `"}`); len(long.Title) != maxTitle {
		t.Fatalf("imported title kept %d characters", len(long.Title))
	}
	// The page's download and load both carry the title.
	h, _ := newTestServer(t, "")
	body := newClient(t, h, "10.0.0.30").get("/appearance").Body.String()
	for _, s := range []string{`class="preset-group">Colourful`, `class="preset-group">High contrast`, `name="title"`, `t.title = d.get("title")`, `f.elements.title.value = t.title`, "Previewing — not saved", `id="theme-discard"`, "beforeunload"} {
		if !strings.Contains(body, s) {
			t.Errorf("appearance page lacks %q", s)
		}
	}
}

var brandRe = regexp.MustCompile(`<span class="brand-name">([^<]*)</span>`)
var tabRe = regexp.MustCompile(`<title>([^<]*)</title>`)

func brandOf(t *testing.T, body string) (header, tab string) {
	t.Helper()
	b, tt := brandRe.FindStringSubmatch(body), tabRe.FindStringSubmatch(body)
	if b == nil || tt == nil {
		t.Fatalf("no brand or <title> in page:\n%s", body[:min(len(body), 1200)])
	}
	return b[1], tt[1]
}

func TestThemeTitleSiteWide(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.31")
	if hd, tab := brandOf(t, c.get("/history").Body.String()); hd != "BackTrackarr" || !strings.HasSuffix(tab, " · BackTrackarr") {
		t.Fatalf("default brand %q / %q", hd, tab)
	}
	c.form("/appearance", url.Values{"title": {"  Our <Shows> \x07" + strings.Repeat("!", 50)}})
	raw, _ := st.GetKV(t.Context(), themeKey)
	saved, _ := parseTheme(raw)
	if want := cleanTitle("Our <Shows> " + strings.Repeat("!", 50)); saved.Title != want || len([]rune(want)) != maxTitle {
		t.Fatalf("saved title %q, want %q", saved.Title, want)
	}
	body := c.get("/history").Body.String()
	hd, tab := brandOf(t, body)
	if !strings.HasPrefix(hd, "Our &lt;Shows&gt; !") || !strings.HasPrefix(tab, "History · Our &lt;Shows&gt;") || strings.Contains(body, "<Shows>") {
		t.Fatalf("custom title not shown escaped: %q / %q", hd, tab)
	}
	// ?nocss=1 drops styling, not the name.
	if hd, _ := brandOf(t, c.get("/history?nocss=1").Body.String()); !strings.HasPrefix(hd, "Our") {
		t.Fatalf("nocss lost the title: %q", hd)
	}
	// Blank goes back to BackTrackarr.
	c.form("/appearance", url.Values{"title": {"   "}})
	if hd, tab := brandOf(t, c.get("/history").Body.String()); hd != "BackTrackarr" || !strings.HasSuffix(tab, " · BackTrackarr") {
		t.Fatalf("blank title brand %q / %q", hd, tab)
	}
}

// The title is part of a person's look; "everyone" makes it the site's.
func TestThemeTitlePerSignIn(t *testing.T) {
	h, st := newTestServer(t, "s3cret")
	me := newClient(t, h, "10.0.0.41")
	me.form("/login", url.Values{"username": {"admin"}, "password": {"s3cret"}})
	me.form("/appearance", url.Values{"title": {"Admin's TV"}})
	if raw, _ := st.GetKV(t.Context(), themeUserPrefix+"admin"); !strings.Contains(raw, `"title":"Admin's TV"`) {
		t.Fatalf("title not saved to the sign-in: %q", raw)
	}
	if hd, _ := brandOf(t, me.get("/history").Body.String()); hd != "Admin&#39;s TV" {
		t.Fatalf("own title %q", hd)
	}
	// Another device, same person.
	other := newClient(t, h, "10.0.0.42")
	other.form("/login", url.Values{"username": {"admin"}, "password": {"s3cret"}})
	if hd, _ := brandOf(t, other.get("/history").Body.String()); hd != "Admin&#39;s TV" {
		t.Fatalf("title didn't follow the sign-in: %q", hd)
	}
	// Signed out (the sign-in page) keeps the site's name.
	anon := newClient(t, h, "10.0.0.43")
	if hd, _ := brandOf(t, anon.get("/login").Body.String()); hd != "BackTrackarr" {
		t.Fatalf("site title changed without the everyone box: %q", hd)
	}
	me.form("/appearance", url.Values{"title": {"Family TV"}, "everyone": {"1"}})
	if hd, tab := brandOf(t, anon.get("/login").Body.String()); hd != "Family TV" || !strings.HasSuffix(tab, " · Family TV") {
		t.Fatalf("everyone box ignored for the title: %q / %q", hd, tab)
	}
}
