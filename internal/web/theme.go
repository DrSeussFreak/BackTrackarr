package web

// Appearance: the owner's theme (colours, corners, font, size, light/dark),
// custom CSS for the whole site and for the signed-in person, and the
// ?nocss=1 escape that turns all of it off for one page load.
//
// The theme is a set of CSS variables that static/app.css already uses, so
// the pickers and any custom CSS work together. It is served as a small
// cached stylesheet, /theme.css, linked from layout.html after app.css.

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	themeKey           = "appearance.theme"       // Theme as JSON
	themeSiteCSSKey    = "appearance.css.site"    // custom CSS for everyone
	themeUserCSSPrefix = "appearance.css.user."   // + user name: custom CSS for one person
	themeVerKey        = "appearance.ver"         // changes on every save, busts the browser cache
	themeUserPrefix    = "appearance.theme.user." // + user name: that person's own look, follows their sign-in
	maxCustomCSS       = 64 << 10
	defaultCorners     = 14 // --r-l in app.css
)

// Theme is what the Appearance page saves, and what a theme file holds.
// An empty colour means "use the built-in colour", which follows light/dark.
type Theme struct {
	Name    string `json:"name,omitempty"`
	Mode    string `json:"mode"` // auto, light or dark
	Accent  string `json:"accent"`
	Bg      string `json:"background"`
	Ink     string `json:"text"`
	Panel   string `json:"cards"`
	Corners int    `json:"corners"` // px for the roundest corners, 0 is square
	Font    string `json:"font"`
	Size    string `json:"size"`
}

type themeOption struct {
	Key, Label, Value string
}

// CSS is the value for a style attribute. Values come only from the fixed
// lists below, never from a request.
func (o themeOption) CSS() template.CSS { return template.CSS(o.Value) }

var themeFonts = []themeOption{
	{"system", "Standard", ""},
	{"rounded", "Rounded", `ui-rounded, "SF Pro Rounded", "Nunito", "Varela Round", system-ui, sans-serif`},
	{"clean", "Clean", `"Helvetica Neue", Helvetica, Arial, sans-serif`},
	{"serif", "Book", `ui-serif, Georgia, Cambria, "Times New Roman", serif`},
	{"mono", "Typewriter", `ui-monospace, SFMono-Regular, Menlo, Consolas, monospace`},
}

var themeSizes = []themeOption{
	{"small", "Smaller", "0.92"},
	{"normal", "Normal", "1"},
	{"large", "Bigger", "1.1"},
	{"xlarge", "Biggest", "1.22"},
}

// The font-size tokens in app.css, scaled by the size picker.
var themeFontTokens = []struct {
	name string
	px   float64
}{{"--fs-xs", 12}, {"--fs-s", 13}, {"--fs", 15}, {"--fs-m", 17}, {"--fs-l", 20}, {"--fs-xl", 26}, {"--fs-2xl", 34}}

func defaultTheme() Theme {
	return Theme{Mode: "auto", Corners: defaultCorners, Font: "system", Size: "normal"}
}

// themePresets are the ready-made themes on the Appearance page.
func themePresets() []Theme {
	d := defaultTheme()
	mk := func(f func(*Theme)) Theme { t := d; f(&t); return t }
	return []Theme{
		mk(func(t *Theme) { t.Name = "Standard" }),
		mk(func(t *Theme) {
			t.Name, t.Mode, t.Accent, t.Bg, t.Ink, t.Panel = "Midnight", "dark", "#818cf8", "#0f172a", "#e2e8f0", "#1e293b"
		}),
		mk(func(t *Theme) {
			t.Name, t.Mode, t.Accent, t.Bg, t.Ink, t.Panel, t.Corners = "Forest", "light", "#15803d", "#f1f5ee", "#1c2a1e", "#ffffff", 10
		}),
		mk(func(t *Theme) {
			t.Name, t.Mode, t.Accent, t.Bg, t.Ink, t.Panel, t.Font, t.Corners = "Paper", "light", "#9a3412", "#f6f1e7", "#2b2420", "#fffdf8", "serif", 4
		}),
		mk(func(t *Theme) { t.Name, t.Accent = "Ocean", "#0369a1" }),
		mk(func(t *Theme) { t.Name, t.Accent, t.Font, t.Corners = "Cosy", "#be185d", "rounded", 22 }),
		mk(func(t *Theme) {
			t.Name, t.Mode, t.Accent, t.Bg, t.Ink, t.Panel, t.Size, t.Corners = "High contrast", "light", "#1d4ed8", "#ffffff", "#000000", "#ffffff", "large", 6
		}),
	}
}

var hexColour = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// cleanColour returns #rrggbb, or "" (the built-in colour) for anything else.
func cleanColour(c string) string {
	c = strings.TrimSpace(c)
	if !hexColour.MatchString(c) {
		return ""
	}
	c = strings.ToLower(c)
	if len(c) == 4 {
		c = "#" + strings.Repeat(c[1:2], 2) + strings.Repeat(c[2:3], 2) + strings.Repeat(c[3:4], 2)
	}
	return c
}

func optionKey(opts []themeOption, key, def string) string {
	for _, o := range opts {
		if o.Key == key {
			return key
		}
	}
	return def
}

func optionValue(opts []themeOption, key string) string {
	for _, o := range opts {
		if o.Key == key {
			return o.Value
		}
	}
	return ""
}

// normalize keeps only values the pickers can produce.
func (t Theme) normalize() Theme {
	d := defaultTheme()
	out := Theme{
		Name:   strings.TrimSpace(t.Name),
		Mode:   t.Mode,
		Accent: cleanColour(t.Accent),
		Bg:     cleanColour(t.Bg),
		Ink:    cleanColour(t.Ink),
		Panel:  cleanColour(t.Panel),
		Font:   optionKey(themeFonts, t.Font, d.Font),
		Size:   optionKey(themeSizes, t.Size, d.Size),
	}
	if len(out.Name) > 60 {
		out.Name = out.Name[:60]
	}
	out.Name = strings.ToValidUTF8(out.Name, "")
	if out.Mode != "light" && out.Mode != "dark" {
		out.Mode = "auto"
	}
	out.Corners = min(max(t.Corners, 0), 24)
	return out
}

// parseTheme reads a saved or imported theme. Missing fields keep defaults.
func parseTheme(raw string) (Theme, error) {
	t := defaultTheme()
	if strings.TrimSpace(raw) == "" {
		return t, nil
	}
	if err := json.Unmarshal([]byte(raw), &t); err != nil {
		return defaultTheme(), err
	}
	return t.normalize(), nil
}

// sanitizeCSS keeps custom CSS from ending its <style> or starting HTML.
// "<" before a letter, "/", "!" or "?" becomes the CSS escape \3c, which is
// still "<" inside a CSS string, so `content: "<b>"` keeps working, but
// can never be read as a tag. Range queries like (width < 600px) are kept.
func sanitizeCSS(css string) string {
	css = strings.ToValidUTF8(css, "")
	css = strings.ReplaceAll(css, "\x00", "")
	css = strings.ReplaceAll(css, "\r\n", "\n")
	if len(css) > maxCustomCSS {
		css = strings.ToValidUTF8(css[:maxCustomCSS], "")
	}
	var b strings.Builder
	b.Grow(len(css))
	for i := 0; i < len(css); i++ {
		c := css[i]
		if c == '<' && i+1 < len(css) {
			n := css[i+1]
			if n == '/' || n == '!' || n == '?' || (n|0x20 >= 'a' && n|0x20 <= 'z') {
				b.WriteString(`\3c `)
				continue
			}
		}
		b.WriteByte(c)
	}
	return strings.TrimSpace(b.String())
}

// luminance of #rrggbb, 0 (black) to 1 (white).
func luminance(hex string) float64 {
	if len(hex) != 7 {
		return 0
	}
	ch := func(s string) float64 {
		v, _ := strconv.ParseUint(s, 16, 8)
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(hex[1:3]) + 0.7152*ch(hex[3:5]) + 0.0722*ch(hex[5:7])
}

// themeVarsCSS turns a theme into CSS variables. It is empty for the
// built-in look. The selector outranks app.css's light and dark blocks.
func themeVarsCSS(t Theme) string {
	t = t.normalize()
	var v []string
	add := func(k, val string) { v = append(v, k+": "+val+";") }
	if t.Accent != "" {
		add("--accent", t.Accent)
		ink := "#ffffff"
		if luminance(t.Accent) > 0.45 {
			ink = "#1c1c1a"
		}
		add("--accent-ink", ink)
		add("--heat3", t.Accent)
	}
	if t.Bg != "" {
		add("--bg", t.Bg)
		if luminance(t.Bg) > 0.4 {
			add("color-scheme", "light")
		} else {
			add("color-scheme", "dark")
		}
	}
	if t.Ink != "" {
		add("--ink", t.Ink)
	}
	if t.Panel != "" {
		add("--panel", t.Panel)
		add("--panel-2", "color-mix(in srgb, var(--panel) 65%, var(--bg))")
	}
	if t.Bg != "" || t.Ink != "" {
		add("--muted", "color-mix(in srgb, var(--ink) 62%, var(--bg))")
		add("--line", "color-mix(in srgb, var(--ink) 14%, var(--bg))")
		add("--heat0", "color-mix(in srgb, var(--ink) 9%, var(--bg))")
	}
	if t.Corners != defaultCorners {
		c := float64(t.Corners)
		add("--r-l", fmt.Sprintf("%.0fpx", c))
		add("--r", fmt.Sprintf("%.0fpx", c*10/14))
		add("--r-s", fmt.Sprintf("%.0fpx", c*6/14))
	}
	if f := optionValue(themeFonts, t.Font); f != "" {
		add("--font", f)
	}
	if scale, _ := strconv.ParseFloat(optionValue(themeSizes, t.Size), 64); scale > 0 && scale != 1 {
		for _, tok := range themeFontTokens {
			add(tok.name, fmt.Sprintf("%.1fpx", tok.px*scale))
		}
	}
	if len(v) == 0 {
		return ""
	}
	return ":root:root:root {\n  " + strings.Join(v, "\n  ") + "\n}\n"
}

// themeStylesheet is everything /theme.css serves: variables, then the
// site's custom CSS, then the person's own.
func themeStylesheet(t Theme, siteCSS, userCSS string) string {
	var b strings.Builder
	b.WriteString("/* BackTrackarr appearance. Add ?nocss=1 to any page's address to turn this off for that page. */\n")
	b.WriteString(themeVarsCSS(t))
	if c := sanitizeCSS(siteCSS); c != "" {
		b.WriteString("\n/* Custom CSS: whole site */\n" + c + "\n")
	}
	if c := sanitizeCSS(userCSS); c != "" {
		b.WriteString("\n/* Custom CSS: just for you */\n" + c + "\n")
	}
	return b.String()
}

// ---------- saved state ----------

type themeState struct {
	mu      sync.Mutex
	loaded  bool
	theme   Theme
	siteCSS string
	ver     string
	users   map[string]*userTheme // each signed-in person's own look, read once
}

// userTheme is one person's saved look. has is false when they never saved
// one, and they get the site's look.
type userTheme struct {
	has   bool
	theme Theme
	ver   string
}

var themeStates sync.Map // *Server -> *themeState

func (s *Server) themeCache() *themeState {
	v, _ := themeStates.LoadOrStore(s, &themeState{})
	return v.(*themeState)
}

// themeNow returns the saved theme, site CSS and version, read from the
// database once and kept in memory until the next save.
func (s *Server) themeNow(ctx context.Context) (Theme, string, string) {
	c := s.themeCache()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.loaded {
		raw, err1 := s.st.GetKV(ctx, themeKey)
		site, err2 := s.st.GetKV(ctx, themeSiteCSSKey)
		ver, err3 := s.st.GetKV(ctx, themeVerKey)
		if err1 != nil || err2 != nil || err3 != nil {
			return defaultTheme(), "", "" // try again next time
		}
		t, err := parseTheme(raw)
		if err != nil {
			s.log.Warn("appearance: saved theme unreadable, using the standard look", "err", err)
		}
		c.theme, c.siteCSS, c.ver, c.loaded = t, site, ver, true
	}
	return c.theme, c.siteCSS, c.ver
}

func userCSSKey(user string) string { return themeUserCSSPrefix + user }

// themeFor is the look for one person: their own saved theme, so it follows
// their sign-in to every browser and device, or the site's when they have
// none. The version changes when either is saved.
func (s *Server) themeFor(ctx context.Context, user string) (Theme, string, string) {
	t, site, ver := s.themeNow(ctx)
	if user == "" {
		return t, site, ver
	}
	c := s.themeCache()
	c.mu.Lock()
	defer c.mu.Unlock()
	u := c.users[user]
	if u == nil {
		raw, err := s.st.GetKV(ctx, themeUserPrefix+user)
		if err != nil {
			return t, site, ver // try again next time
		}
		u = &userTheme{}
		if raw != "" {
			var data struct {
				Theme Theme  `json:"theme"`
				Ver   string `json:"ver"`
			}
			if json.Unmarshal([]byte(raw), &data) == nil {
				u.has, u.theme, u.ver = true, data.Theme.normalize(), data.Ver
			}
		}
		if c.users == nil {
			c.users = map[string]*userTheme{}
		}
		c.users[user] = u
	}
	if !u.has {
		return t, site, ver
	}
	return u.theme, site, ver + "." + u.ver
}

// saveUserTheme keeps t as user's own look.
func (s *Server) saveUserTheme(ctx context.Context, user string, t Theme) error {
	t = t.normalize()
	ver := strconv.FormatInt(time.Now().UnixNano(), 36)
	raw, err := json.Marshal(map[string]any{"theme": t, "ver": ver})
	if err != nil {
		return err
	}
	c := s.themeCache()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := s.st.SetKV(ctx, themeUserPrefix+user, string(raw)); err != nil {
		return err
	}
	if c.users == nil {
		c.users = map[string]*userTheme{}
	}
	c.users[user] = &userTheme{has: true, theme: t, ver: ver}
	return nil
}

// themeUserWriter carries who is signed in down to render, which only
// sees the ResponseWriter.
type themeUserWriter struct {
	http.ResponseWriter
	user string
}

func (t themeUserWriter) Unwrap() http.ResponseWriter { return t.ResponseWriter }

func (t themeUserWriter) Flush() {
	if f, ok := t.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func withThemeUser(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	if u := currentAuth(r).User; u != "" {
		return themeUserWriter{w, u}
	}
	return w
}

func themeUserOf(w http.ResponseWriter) string {
	for range 16 {
		if t, ok := w.(themeUserWriter); ok {
			return t.user
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return ""
		}
		w = u.Unwrap()
	}
	return ""
}

// saveTheme stores the theme and custom CSS. userCSS is skipped when user
// is "" (nobody known to be signed in).
func (s *Server) saveTheme(ctx context.Context, t Theme, siteCSS, user, userCSS string) error {
	t = t.normalize()
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	c := s.themeCache()
	c.mu.Lock()
	defer c.mu.Unlock()
	siteCSS = sanitizeCSS(siteCSS)
	if err := s.st.SetKV(ctx, themeKey, string(raw)); err != nil {
		return err
	}
	if err := s.st.SetKV(ctx, themeSiteCSSKey, siteCSS); err != nil {
		return err
	}
	if user != "" {
		if err := s.st.SetKV(ctx, userCSSKey(user), sanitizeCSS(userCSS)); err != nil {
			return err
		}
	}
	ver := strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := s.st.SetKV(ctx, themeVerKey, ver); err != nil {
		return err
	}
	c.theme, c.siteCSS, c.ver, c.loaded = t, siteCSS, ver, true
	return nil
}

// ---------- the ?nocss=1 escape ----------

// noCSSWriter marks a page load that asked for ?nocss=1. render sees it and
// leaves the theme and custom CSS out.
type noCSSWriter struct{ http.ResponseWriter }

func (n noCSSWriter) Unwrap() http.ResponseWriter { return n.ResponseWriter }

func (n noCSSWriter) Flush() {
	if f, ok := n.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func wantsNoCSS(r *http.Request) bool {
	v := r.URL.Query().Get("nocss")
	return v != "" && v != "0" && v != "false"
}

// withNoCSS wraps the whole site, so every page honours ?nocss=1.
func withNoCSS(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wantsNoCSS(r) {
			w = noCSSWriter{w}
		}
		h.ServeHTTP(w, r)
	})
}

func noCSSRequested(w http.ResponseWriter) bool {
	for range 16 {
		if _, ok := w.(noCSSWriter); ok {
			return true
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return false
		}
		w = u.Unwrap()
	}
	return false
}

// themeLayout adds what layout.html needs: the stylesheet link and the
// forced light/dark mode, or NoCSS for an escaped load.
func (s *Server) themeLayout(w http.ResponseWriter, data M) {
	if noCSSRequested(w) {
		data["NoCSS"] = true
		return
	}
	t, _, ver := s.themeFor(context.Background(), themeUserOf(w))
	if ver != "" {
		data["ThemeCSS"] = "/theme.css?v=" + ver
	}
	if t.Mode == "light" || t.Mode == "dark" {
		data["ThemeMode"] = t.Mode
	}
}

// ---------- pages ----------

func (s *Server) routesTheme(root, admin *http.ServeMux) {
	root.HandleFunc("GET /theme.css", s.themeCSS) // the sign-in page uses it too
	admin.HandleFunc("GET /appearance", s.appearancePage)
	admin.HandleFunc("POST /appearance", s.appearanceSave)
	admin.HandleFunc("POST /appearance/preview", s.appearancePreview)
}

// themeUser is who /theme.css is for. It sits outside the sign-in guard,
// so it checks the session itself and serves only that person's CSS.
func (s *Server) themeUser(r *http.Request) string {
	if !s.authEnabled(r.Context()) {
		return s.cfg.AdminUser
	}
	if sess, _ := s.sessionFromCookie(r); sess != nil && sess.MFADone {
		return sess.User
	}
	return ""
}

func (s *Server) themeCSS(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := s.themeUser(r)
	t, site, ver := s.themeFor(ctx, user)
	userCSS := ""
	if user != "" {
		userCSS, _ = s.st.GetKV(ctx, userCSSKey(user))
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if ver != "" && r.URL.Query().Get("v") == ver {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	w.Write([]byte(themeStylesheet(t, site, userCSS)))
}

// themeFromForm reads the Appearance form. A colour is "" (built-in), a
// swatch, or "custom" with the colour in <name>_custom.
func themeFromForm(r *http.Request) Theme {
	col := func(k string) string {
		v := r.FormValue(k)
		if v == "custom" {
			v = r.FormValue(k + "_custom")
		}
		return cleanColour(v)
	}
	corners, err := strconv.Atoi(r.FormValue("corners"))
	if err != nil {
		corners = defaultCorners
	}
	return Theme{
		Name:    r.FormValue("name"),
		Mode:    r.FormValue("mode"),
		Accent:  col("accent"),
		Bg:      col("background"),
		Ink:     col("text"),
		Panel:   col("cards"),
		Corners: corners,
		Font:    r.FormValue("font"),
		Size:    r.FormValue("size"),
	}.normalize()
}

func (s *Server) appearancePreview(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4*maxCustomCSS)
	if err := r.ParseMultipartForm(4 * maxCustomCSS); err != nil && err != http.ErrNotMultipart {
		http.Error(w, "too big", http.StatusRequestEntityTooLarge)
		return
	}
	userCSS := ""
	if currentAuth(r).User != "" {
		userCSS = r.FormValue("css_user")
	}
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Write([]byte(themeStylesheet(themeFromForm(r), r.FormValue("css_site"), userCSS)))
}

func (s *Server) appearanceSave(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4*maxCustomCSS)
	if err := r.ParseMultipartForm(4 * maxCustomCSS); err != nil && err != http.ErrNotMultipart {
		s.flash(w, r, "/appearance", "That was too much custom CSS to save. Keep it under 64 KB.")
		return
	}
	user := currentAuth(r).User
	ctx := r.Context()
	t := themeFromForm(r)
	// With sign-in off there is only one look, so it is everyone's.
	everyone := user == "" || !s.authEnabled(ctx) || r.FormValue("everyone") != ""
	site := t
	if !everyone {
		site, _, _ = s.themeNow(ctx) // keep the site's look, still save the CSS boxes
	}
	if err := s.saveTheme(ctx, site, r.FormValue("css_site"), user, r.FormValue("css_user")); err != nil {
		s.fail(w, err)
		return
	}
	if user != "" {
		if err := s.saveUserTheme(ctx, user, t); err != nil {
			s.fail(w, err)
			return
		}
	}
	msg := "Saved. Your look now follows your sign-in to every browser and device."
	if !s.authEnabled(ctx) {
		msg = "Saved. Every page now uses this look."
	} else if everyone && user != "" {
		msg = "Saved. Your look follows your sign-in, and it's now the look for everyone else and the sign-in page too."
	} else if user == "" {
		msg = "Saved. Every page now uses this look."
	}
	s.flash(w, r, "/appearance", msg)
}

type themeSwatch struct{ Name, Hex string }

type themeColourField struct {
	Key, Label, Help, Value, Fallback string
	Custom                            bool // Value is not one of the swatches
	Swatches                          []themeSwatch
}

var themeSwatches = map[string][]themeSwatch{
	"accent": {{"Orange", "#c2410c"}, {"Red", "#b91c1c"}, {"Pink", "#be185d"}, {"Purple", "#7c3aed"}, {"Indigo", "#4f46e5"}, {"Blue", "#0369a1"}, {"Teal", "#0f766e"}, {"Green", "#15803d"}},
	"background": {{"White", "#ffffff"}, {"Warm paper", "#f6f1e7"}, {"Cool grey", "#eef2f7"}, {"Mint", "#f1f5ee"},
		{"Charcoal", "#161615"}, {"Navy", "#0f172a"}, {"Black", "#000000"}},
	"text":  {{"Near black", "#1c1c1a"}, {"Ink blue", "#0f172a"}, {"Brown", "#2b2420"}, {"Black", "#000000"}, {"Off white", "#efeee9"}, {"Pale blue", "#e2e8f0"}, {"White", "#ffffff"}},
	"cards": {{"White", "#ffffff"}, {"Cream", "#fffdf8"}, {"Snow", "#f8fafc"}, {"Dark grey", "#222220"}, {"Slate", "#1e293b"}, {"Near black", "#111111"}},
}

func themeColourFields(t Theme) []themeColourField {
	f := func(key, label, help, val, fallback string) themeColourField {
		sw := themeSwatches[key]
		custom := val != ""
		for _, s := range sw {
			if s.Hex == val {
				custom = false
			}
		}
		return themeColourField{Key: key, Label: label, Help: help, Value: val, Fallback: fallback, Custom: custom, Swatches: sw}
	}
	return []themeColourField{
		f("accent", "Accent", "buttons, links and highlights", t.Accent, "#c2410c"),
		f("background", "Background", "behind everything", t.Bg, "#f6f6f4"),
		f("text", "Text", "words on the page", t.Ink, "#1c1c1a"),
		f("cards", "Cards", "the boxes things sit in", t.Panel, "#ffffff"),
	}
}

func (s *Server) appearancePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := currentAuth(r).User
	t, site, _ := s.themeFor(ctx, user)
	userCSS := ""
	if user != "" {
		userCSS, _ = s.st.GetKV(ctx, userCSSKey(user))
	}
	presets, _ := json.Marshal(themePresets())
	s.render(w, "appearance", M{"Title": "Appearance", "Nav": "appearance", "Theme": t, "Colours": themeColourFields(t),
		"Fonts": themeFonts, "Sizes": themeSizes, "Presets": themePresets(), "PresetsJSON": string(presets),
		"DefaultJSON": mustJSON(defaultTheme()), "SiteCSS": site, "UserCSS": userCSS, "Me": user, "SignIn": user != "" && s.authEnabled(ctx),
		"Flash": takeFlash(w, r)})
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
