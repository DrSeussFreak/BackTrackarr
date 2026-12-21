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
	"unicode"
	"unicode/utf8"
)

const (
	themeKey           = "appearance.theme"       // Theme as JSON
	themeSiteCSSKey    = "appearance.css.site"    // custom CSS for everyone
	themeUserCSSPrefix = "appearance.css.user."   // + user name: custom CSS for one person
	themeVerKey        = "appearance.ver"         // changes on every save, busts the browser cache
	themeUserPrefix    = "appearance.theme.user." // + user name: that person's own look, follows their sign-in
	maxCustomCSS       = 64 << 10
	defaultCorners     = 14 // --r-l in app.css
	defaultTitle       = "BackTrackarr"
	maxTitle           = 40 // characters
)

// Theme is what the Appearance page saves, and what a theme file holds.
// An empty colour means "use the built-in colour", which follows light/dark.
type Theme struct {
	Name    string `json:"name,omitempty"`
	Title   string `json:"title,omitempty"` // replaces "BackTrackarr" in the header and tab; "" is BackTrackarr
	Mode    string `json:"mode"`            // auto, light or dark
	Accent  string `json:"accent"`
	Bg      string `json:"background"`
	Ink     string `json:"text"`
	Panel   string `json:"cards"`
	Corners int    `json:"corners"` // px for the roundest corners, 0 is square
	Font    string `json:"font"`
	Size    string `json:"size"`
	// Hidden is the sections taken off the site and the apps (sections.go
	// keys, like "games"). Nothing is deleted.
	Hidden []string `json:"hidden,omitempty"`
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

// themePresetGroups orders the ready-made themes on the Appearance page.
var themePresetGroups = []string{"Follows your device", "Light", "Dark", "Colourful", "High contrast"}

// themePresetRows are the ready-made themes that set their own colours.
// Text and the accent stay readable (at least 4.5:1) on the background and
// the cards, and so does button text on the accent; theme_test checks.
var themePresetRows = []struct {
	group, name, mode, bg, panel, ink, accent, font string
	corners                                         int
	size                                            string
}{
	{"Light", "Forest", "light", "#f1f5ee", "#ffffff", "#1c2a1e", "#15803d", "system", 10, "normal"},
	{"Light", "Paper", "light", "#f6f1e7", "#fffdf8", "#2b2420", "#9a3412", "serif", 4, "normal"},
	{"Light", "Sky", "light", "#f0f9ff", "#ffffff", "#0c2a3d", "#0369a1", "clean", 14, "normal"},
	{"Light", "Mint", "light", "#effaf6", "#ffffff", "#0f2e25", "#0f766e", "system", 18, "normal"},
	{"Light", "Lavender", "light", "#f5f3ff", "#ffffff", "#2e1065", "#6d28d9", "rounded", 14, "normal"},
	{"Light", "Sunset", "light", "#fff7ed", "#ffffff", "#3b1d0f", "#be123c", "system", 14, "normal"},
	{"Light", "Snow", "light", "#ffffff", "#f8fafc", "#0f172a", "#2563eb", "clean", 8, "normal"},
	{"Light", "Linen", "light", "#faf6f0", "#ffffff", "#3a2e22", "#8a4b16", "serif", 10, "normal"},
	{"Light", "Sage", "light", "#eef2ec", "#f8faf6", "#22301f", "#3f6212", "system", 12, "normal"},
	{"Light", "Blush", "light", "#fdf2f4", "#ffffff", "#3b1220", "#be185d", "rounded", 18, "normal"},
	{"Light", "Butter", "light", "#fefbea", "#ffffff", "#33290a", "#a16207", "system", 14, "normal"},
	{"Light", "Stone", "light", "#f5f5f4", "#ffffff", "#1c1917", "#57534e", "clean", 6, "normal"},
	{"Light", "Cloud", "light", "#f1f5f9", "#ffffff", "#1e293b", "#4f46e5", "system", 14, "normal"},
	{"Light", "Peach", "light", "#fff4ee", "#ffffff", "#3d1f12", "#c2410c", "rounded", 20, "normal"},
	{"Light", "Seafoam", "light", "#ecfdf8", "#ffffff", "#063b30", "#047857", "system", 14, "normal"},
	{"Light", "Lilac", "light", "#f8f4fc", "#ffffff", "#2c1a3f", "#8b21a8", "system", 16, "normal"},
	{"Light", "Newsprint", "light", "#f4f1ea", "#fbfaf6", "#111111", "#b91c1c", "serif", 0, "normal"},
	{"Light", "Notebook", "light", "#fdfdf7", "#ffffff", "#1f2a44", "#1d4ed8", "mono", 4, "normal"},
	{"Light", "Sand", "light", "#f7f0e1", "#fffaf0", "#3a2f1c", "#9a5b13", "system", 10, "normal"},
	{"Light", "Ice", "light", "#eff8fb", "#ffffff", "#0b2530", "#0e7490", "clean", 10, "normal"},
	{"Dark", "Midnight", "dark", "#0f172a", "#1e293b", "#e2e8f0", "#818cf8", "system", 14, "normal"},
	{"Dark", "Graphite", "dark", "#18181b", "#232327", "#e4e4e7", "#38bdf8", "clean", 14, "normal"},
	{"Dark", "Plum", "dark", "#1e1526", "#2a1f35", "#ece4f3", "#d8b4fe", "system", 18, "normal"},
	{"Dark", "Coffee", "dark", "#1c1512", "#2a201b", "#efe6dc", "#f59e0b", "serif", 14, "normal"},
	{"Dark", "Deep sea", "dark", "#04202b", "#0b3140", "#e0f2f7", "#22d3ee", "system", 14, "normal"},
	{"Dark", "Matrix", "dark", "#000000", "#031a09", "#00ff41", "#7dff9b", "mono", 0, "normal"},
	{"Dark", "Charcoal", "dark", "#161615", "#222220", "#efeee9", "#fb923c", "system", 14, "normal"},
	{"Dark", "Night forest", "dark", "#0d1a12", "#15261b", "#dcefe1", "#4ade80", "system", 10, "normal"},
	{"Dark", "Wine", "dark", "#1f0d14", "#2d1520", "#f5e1e8", "#fb7185", "system", 16, "normal"},
	{"Dark", "Ember", "dark", "#1a0f0a", "#291812", "#f6e4d8", "#fb923c", "system", 12, "normal"},
	{"Dark", "Steel", "dark", "#111827", "#1f2937", "#e5e7eb", "#60a5fa", "clean", 8, "normal"},
	{"Dark", "Aubergine", "dark", "#1a1024", "#261734", "#eee5f6", "#c084fc", "rounded", 20, "normal"},
	{"Dark", "Moss", "dark", "#141a10", "#1e2718", "#e3ecd8", "#a3e635", "system", 10, "normal"},
	{"Dark", "Ink", "dark", "#0b0d12", "#151923", "#d7dce6", "#93c5fd", "serif", 6, "normal"},
	{"Dark", "Slate night", "dark", "#0f1417", "#1a2227", "#dde6ea", "#2dd4bf", "system", 14, "normal"},
	{"Dark", "Dusk", "dark", "#1b1530", "#272042", "#e8e4f7", "#f9a8d4", "rounded", 18, "normal"},
	{"Dark", "Cocoa", "dark", "#201812", "#2e231b", "#f1e7dc", "#e9b872", "serif", 10, "normal"},
	{"Dark", "Amber screen", "dark", "#0d0a00", "#1a1400", "#ffbf3f", "#ffd27a", "mono", 0, "normal"},
	{"Dark", "Arctic night", "dark", "#0a1620", "#122230", "#e1eef7", "#7dd3fc", "clean", 12, "normal"},
	{"Dark", "Velvet", "dark", "#14070f", "#22101a", "#f3e0ea", "#f472b6", "system", 16, "normal"},
	{"Dark", "Obsidian", "dark", "#050505", "#121212", "#e8e8e8", "#a78bfa", "clean", 8, "normal"},
	{"Colourful", "Ocean blue", "dark", "#0b3d91", "#0f4cad", "#ffffff", "#ffd166", "rounded", 16, "normal"},
	{"Colourful", "Tangerine", "light", "#ffe8d1", "#fff6ec", "#3d1a00", "#b23a00", "rounded", 18, "normal"},
	{"Colourful", "Lemonade", "light", "#fff7b3", "#fffbe0", "#2f2a00", "#8a4b00", "system", 16, "normal"},
	{"Colourful", "Bubblegum", "light", "#ffd6ec", "#fff0f8", "#3d0a26", "#a3195b", "rounded", 22, "normal"},
	{"Colourful", "Lime", "light", "#e3f9c2", "#f4fde6", "#1c2e05", "#3f6212", "system", 14, "normal"},
	{"Colourful", "Grape", "dark", "#3b0a5c", "#4c1475", "#f6eaff", "#ffd60a", "rounded", 18, "normal"},
	{"Colourful", "Teal pop", "dark", "#004d4d", "#006060", "#ffffff", "#ffe066", "system", 14, "normal"},
	{"Colourful", "Cherry", "dark", "#5c0a1e", "#740f28", "#fff0f3", "#ffd166", "system", 12, "normal"},
	{"Colourful", "Royal", "dark", "#1e1b6b", "#2a2690", "#f0efff", "#fcd34d", "serif", 10, "normal"},
	{"Colourful", "Jungle", "dark", "#0b3b24", "#0f4d2f", "#ecfff3", "#fde047", "system", 14, "normal"},
	{"Colourful", "Sunrise", "light", "#ffe4c4", "#fff3e3", "#3b1606", "#b8341b", "system", 16, "normal"},
	{"Colourful", "Sky blue", "light", "#cfe8ff", "#eaf4ff", "#06223f", "#1d4ed8", "rounded", 18, "normal"},
	{"Colourful", "Retro", "light", "#f4e3c1", "#fbf1dc", "#2d1b0e", "#963812", "mono", 4, "normal"},
	{"Colourful", "Neon", "dark", "#0a0014", "#160029", "#f3e8ff", "#22ff88", "mono", 8, "normal"},
	{"Colourful", "Synthwave", "dark", "#1a0933", "#2a1150", "#fbe7ff", "#ff71ce", "rounded", 14, "normal"},
	{"Colourful", "Mango", "light", "#ffd98a", "#ffeec4", "#2e1a00", "#8f2d00", "rounded", 20, "normal"},
	{"Colourful", "Flamingo", "light", "#ffc8d6", "#ffe6ed", "#3a0716", "#9d174d", "system", 18, "normal"},
	{"Colourful", "Ocean teal", "light", "#bff0ea", "#e3faf7", "#032e2a", "#0f5f58", "system", 14, "normal"},
	{"High contrast", "High contrast", "light", "#ffffff", "#ffffff", "#000000", "#1d4ed8", "system", 6, "large"},
	{"High contrast", "High contrast dark", "dark", "#000000", "#121212", "#ffffff", "#facc15", "system", 6, "large"},
	{"High contrast", "Yellow on black", "dark", "#000000", "#0d0d0d", "#ffff00", "#00ffff", "clean", 4, "large"},
	{"High contrast", "Black on yellow", "light", "#ffff00", "#fff9a6", "#000000", "#1a1aa6", "clean", 4, "large"},
	{"High contrast", "White on blue", "dark", "#002b80", "#003399", "#ffffff", "#ffe14d", "clean", 6, "large"},
}

// themePreset is a ready-made theme and the group it shows in.
type themePreset struct {
	Group string
	Theme Theme
}

// themePresetList is every ready-made theme, in page order. None sets a
// title, so trying one keeps the name you typed.
func themePresetList() []themePreset {
	d := defaultTheme()
	mk := func(f func(*Theme)) Theme { t := d; f(&t); return t }
	auto := themePresetGroups[0]
	out := []themePreset{
		{auto, mk(func(t *Theme) { t.Name = "Standard" })},
		{auto, mk(func(t *Theme) { t.Name, t.Accent = "Ocean", "#0369a1" })},
		{auto, mk(func(t *Theme) { t.Name, t.Accent, t.Font, t.Corners = "Cosy", "#be185d", "rounded", 22 })},
	}
	for _, g := range themePresetGroups[1:] {
		for _, r := range themePresetRows {
			if r.group != g {
				continue
			}
			out = append(out, themePreset{g, Theme{Name: r.name, Mode: r.mode, Bg: r.bg, Panel: r.panel, Ink: r.ink, Accent: r.accent,
				Font: r.font, Corners: r.corners, Size: r.size}})
		}
	}
	return out
}

// themePresets is just the themes, indexed as the page's buttons are.
func themePresets() []Theme {
	list := themePresetList()
	out := make([]Theme, len(list))
	for i, p := range list {
		out[i] = p.Theme
	}
	return out
}

// themePresetCard is one button on the page: Index points into themePresets.
type themePresetCard struct {
	Index int
	Theme
}

type themePresetSection struct {
	Name  string
	Cards []themePresetCard
}

func themePresetSections() []themePresetSection {
	var out []themePresetSection
	for _, g := range themePresetGroups {
		sec := themePresetSection{Name: g}
		for i, p := range themePresetList() {
			if p.Group == g {
				sec.Cards = append(sec.Cards, themePresetCard{i, p.Theme})
			}
		}
		out = append(out, sec)
	}
	return out
}

// cleanTitle keeps a custom title to maxTitle characters with no control
// characters (or invisible text-direction overrides). Templates escape it.
func cleanTitle(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxTitle {
		s = strings.TrimSpace(string([]rune(s)[:maxTitle]))
	}
	return s
}

// brand is the name in the header and the browser tab.
func (t Theme) brand() string {
	if b := cleanTitle(t.Title); b != "" {
		return b
	}
	return defaultTitle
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
		Title:  cleanTitle(t.Title),
		Mode:   t.Mode,
		Accent: cleanColour(t.Accent),
		Bg:     cleanColour(t.Bg),
		Ink:    cleanColour(t.Ink),
		Panel:  cleanColour(t.Panel),
		Font:   optionKey(themeFonts, t.Font, d.Font),
		Size:   optionKey(themeSizes, t.Size, d.Size),
		Hidden: cleanHidden(t.Hidden),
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

// contrast is the WCAG contrast ratio of two #rrggbb colours, 1 to 21.
func contrast(a, b string) float64 {
	x, y := luminance(a), luminance(b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

// accentInk is the text colour on accent buttons: white or near black,
// whichever reads better.
func accentInk(accent string) string {
	if contrast("#1c1c1a", accent) > contrast("#ffffff", accent) {
		return "#1c1c1a"
	}
	return "#ffffff"
}

// themeVarsCSS turns a theme into CSS variables. It is empty for the
// built-in look. The selector outranks app.css's light and dark blocks.
func themeVarsCSS(t Theme) string {
	t = t.normalize()
	var v []string
	add := func(k, val string) { v = append(v, k+": "+val+";") }
	if t.Accent != "" {
		add("--accent", t.Accent)
		add("--accent-ink", accentInk(t.Accent))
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
// The custom title is kept even then: it is text, not styling.
func (s *Server) themeLayout(w http.ResponseWriter, data M) {
	t, _, ver := s.themeFor(context.Background(), themeUserOf(w))
	data["Brand"] = t.brand()
	user := themeUserOf(w)
	data["Hide"] = s.withDenied(context.Background(), user, hideSet(t.Hidden))
	data["HideSections"] = s.allowedSections(context.Background(), user, themeSections(t)) // the editor in the shortcuts panel; Appearance passes the same
	if nav, _ := data["Nav"].(string); sectionLabel(nav) != "" {
		data["SectionKey"], data["SectionLabel"] = nav, sectionLabel(nav)
	}
	if noCSSRequested(w) {
		data["NoCSS"] = true
		return
	}
	if ver != "" {
		data["ThemeCSS"] = "/theme.css?v=" + ver
	}
	if t.Mode == "light" || t.Mode == "dark" {
		data["ThemeMode"] = t.Mode
	}
}

// ---------- pages ----------

func (s *Server) routesTheme(root *http.ServeMux, admin *routeMux) {
	root.HandleFunc("GET /theme.css", s.themeCSS) // the sign-in page uses it too
	admin.HandleFunc("GET /appearance", s.appearancePage)
	admin.HandleFunc("POST /appearance", s.appearanceSave)
	admin.HandleFunc("POST /appearance/preview", s.appearancePreview)
	admin.HandleFunc("POST /sections", s.sectionsSave) // the Hide/Show button and shortcut panel on every page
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
		Title:   r.FormValue("title"),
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
	if h, ok := hiddenFromForm(r); ok {
		t.Hidden = s.dropDenied(ctx, user, cleanHidden(h))
	} else { // a post without the Sections group keeps what was hidden
		cur, _, _ := s.themeFor(ctx, user)
		t.Hidden = cur.Hidden
	}
	// With sign-in off there is only one look, so it is everyone's. Only
	// someone who may change Settings changes the look for everyone.
	siteOK := permsOf(r).can("settings")
	everyone := user == "" || !s.authEnabled(ctx) || (siteOK && r.FormValue("everyone") != "")
	site := t
	if !everyone {
		site, _, _ = s.themeNow(ctx) // keep the site's look, still save the CSS boxes
	}
	siteCSS := r.FormValue("css_site")
	if !siteOK {
		_, siteCSS, _ = s.themeNow(ctx)
	}
	if err := s.saveTheme(ctx, site, siteCSS, user, r.FormValue("css_user")); err != nil {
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
		"Fonts": themeFonts, "Sizes": themeSizes, "PresetSections": themePresetSections(), "PresetCount": len(themePresets()), "PresetsJSON": string(presets),
		"HideSections": s.allowedSections(ctx, user, themeSections(t)),
		"DefaultJSON":  mustJSON(defaultTheme()), "SiteCSS": site, "UserCSS": userCSS, "Me": user, "SignIn": user != "" && s.authEnabled(ctx),
		"DefaultTitle": defaultTitle, "MaxTitle": maxTitle,
		"Flash": takeFlash(w, r)})
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
