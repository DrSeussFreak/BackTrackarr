package web

import (
	"net/http"
	"net/url"
	"strings"
	"sync"

	"golang.org/x/net/html"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// Some of the website's buttons only work through its scripts (they fetch
// and redraw part of the page). For the apps, each becomes something they
// already draw: a small form that posts to the same route, or a button with
// an Act the apps know (Plex sign-in, which needs plex.tv in a browser).

// wantsBlocks: the request came from an app drawing pages from blocks.
func wantsBlocks(r *http.Request) bool { return r.Header.Get("X-View") == "blocks" }

// writeBlocks answers with a page of blocks the app shows in place.
func writeBlocks(w http.ResponseWriter, title string, blocks []Block) {
	if blocks == nil {
		blocks = []Block{}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"page": "blocks", "Title": title, "Blocks": blocks})
}

func postForm(action string, kids ...Block) Block {
	return Block{T: "form", Action: action, Method: "post", Children: kids}
}

func hidden(name, value string) Block {
	return Block{T: "field", Type: "hidden", Name: name, Value: value}
}

// scripted gives the native stand-in for a script-only part of a page.
func (c *conv) scripted(n *html.Node) ([]Block, bool) {
	if n.Type != html.ElementNode {
		return nil, false
	}
	text := squeeze(plainText(n, false))
	if hasClass(n, "conn-test") {
		row := n.Parent
		for row != nil && !hasClass(row, "conn") {
			row = row.Parent
		}
		if row == nil {
			return nil, true
		}
		return []Block{postForm("/connections/test", hidden("id", attr(row, "data-id")),
			Block{T: "button", Text: "Test", Style: "ghost"})}, true
	}
	if hasClass(n, "settings-filter") {
		return []Block{c.settingsFilter(n)}, true
	}
	if hasClass(n, "show-app") {
		return []Block{{T: "link", Text: text, Href: "/settings?app=" + url.QueryEscape(attr(n, "data-app")), Style: "ghost"}}, true
	}
	if hasClass(n, "card-preset") {
		name := text
		if b := find(n, func(k *html.Node) bool { return k.Data == "b" }); b != nil {
			name = squeeze(plainText(b, false))
		}
		mode := ""
		if sm := find(n, func(k *html.Node) bool { return k.Data == "small" }); sm != nil {
			mode = " (" + squeeze(plainText(sm, false)) + ")"
		}
		return []Block{{T: "button", Text: "Use " + name + mode, Style: "ghost", Action: "/appearance/look", Name: "preset", Value: attr(n, "data-preset")}}, true
	}
	if n.Data == "label" && attr(n, "for") == "theme-import" {
		return nil, true // the import box comes with Download this theme
	}
	if n.Data == "button" {
		if id := copyTarget(n); id != "" {
			if el := find(rootOf(n), func(k *html.Node) bool { return attr(k, "id") == id }); el != nil {
				return []Block{{T: "button", Text: text, Style: "ghost", Act: "copy", Value: squeeze(plainText(el, false))}}, true
			}
		}
	}
	switch attr(n, "id") {
	case "theme-export":
		return []Block{
			{T: "link", Href: "/appearance/export", Text: text, Style: "ghost"},
			{T: "field", Type: "file", Name: "theme", Label: "Or load a theme file", Accept: ".json,application/json"},
			{T: "button", Text: "Use the loaded file", Style: "ghost", Action: "/appearance/look"},
		}, true
	case "theme-reset":
		return []Block{{T: "button", Text: text, Style: "ghost", Action: "/appearance/look", Name: "reset", Value: "1",
			Confirm: "Go back to the standard look? Your site name and custom CSS stay."}}, true
	case "home-customize":
		return []Block{{T: "link", Href: "/home/customize", Text: text, Style: "ghost"}}, true
	case "conn-all":
		return []Block{postForm("/connections/test-all", Block{T: "button", Text: text})}, true
	case "test-private":
		// Inside the site-details form: it sends that form's Private address.
		return []Block{{T: "button", Text: text, Style: "ghost", Action: "/setup/address/test"}}, true
	case "plex-check":
		return []Block{postForm("/setup/plex/check", Block{T: "button", Text: text, Style: "ghost"})}, true
	case "plex-signin":
		return []Block{{T: "button", Text: text, Act: "plex"}}, true
	case "find-apps":
		return []Block{postForm("/setup/scan", Block{T: "button", Text: text})}, true
	case "add-app":
		// The page's own pieces have no names; the app gets a whole form.
		sel := find(n.Parent, func(k *html.Node) bool { return attr(k, "id") == "add-kind" })
		kind := Block{T: "field", Type: "select", Name: "kind", Label: "App"}
		if sel != nil {
			kind.Options = optionsOf(sel)
			if len(kind.Options) > 0 {
				kind.Value = kind.Options[0].Value
			}
		}
		return []Block{postForm("/setup/app", kind,
			Block{T: "field", Type: "url", Name: "url", Label: "Address", Placeholder: "http://localhost:7879", Required: true},
			Block{T: "field", Type: "password", Name: "key", Label: "API key or token", Required: true},
			Block{T: "field", Type: "text", Name: "name", Label: "Name (optional)", Placeholder: "e.g. radarr-4k"},
			Block{T: "button", Text: "Add"})}, true
	case "arr-hooks":
		return []Block{{T: "link", Href: "/setup/arr/hooks", Text: "Check instant updates", Style: "ghost"}}, true
	}
	return nil, false
}

// connectionTestAll tests every connected app, three at a time.
func (s *Server) connectionTestAll(w http.ResponseWriter, r *http.Request) {
	var ids []string
	for _, st := range s.eng.ConnStates(r.Context()) {
		if st.Status != "off" {
			ids = append(ids, st.ID)
		}
	}
	results := make([]core.ConnResult, len(ids))
	var wg sync.WaitGroup
	slots := make(chan struct{}, 3)
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i], _ = s.eng.TestConnection(r.Context(), id, nil)
		}()
	}
	wg.Wait()
	done(w, r, "/connections", connSummary(results))
}

func connSummary(rs []core.ConnResult) string {
	if len(rs) == 0 {
		return "Nothing is connected yet."
	}
	n := map[string]int{}
	for _, r := range rs {
		n[r.Status]++
	}
	parts := []string{count(n["ok"], "working", "working")}
	if n["warn"] > 0 {
		parts = append(parts, count(n["warn"], "needs attention", "need attention"))
	}
	if n["fail"] > 0 {
		parts = append(parts, count(n["fail"], "failing", "failing"))
	}
	return strings.Join(parts, ", ") + "."
}

func count(n int, one, many string) string {
	return num(int64(n)) + " " + plural(n, one, many)
}

// connectionMessage is one test's result in a sentence, for the apps.
func connectionMessage(res core.ConnResult) string {
	msg := res.Name + ": " + res.Headline
	if res.Fix != "" {
		msg += " How to fix: " + res.Fix
	}
	return msg
}

// foundAppBlocks: the apps found on the network, each with its own Connect form.
func foundAppBlocks(found []foundApp) []Block {
	out := []Block{{T: "h", Level: 1, Text: "Apps found"}}
	if len(found) == 0 {
		return append(out, Block{T: "p", Runs: []Run{{Text: "Nothing new was found. Add one by hand on Setup."}}, Cls: "muted"})
	}
	out = append(out, Block{T: "p", Cls: "muted small", Runs: []Run{{Text: "Paste each app's key and press Connect. Apps don't hand out their keys, so you copy one from each.", Cls: "muted small"}}})
	for _, f := range found {
		kids := []Block{
			{T: "h", Level: 2, Text: f.Label},
			{T: "p", Cls: "muted small", Runs: []Run{{Text: f.URL, Code: true, Cls: "muted small"}}},
			hidden("kind", f.Kind), hidden("url", f.URL),
		}
		if f.HasKey {
			kids = append(kids, hidden("auto", "1"), Block{T: "p", Cls: "ok small", Runs: []Run{{Text: "Its key was found in " + f.KeyFrom + ".", Cls: "ok small"}}})
		} else {
			kids = append(kids,
				Block{T: "p", Cls: "small", Runs: []Run{{Text: "Find the key under " + f.KeyHelp + ". "}, {Text: "Open " + f.Label + " ↗", Href: f.KeyURL}}},
				Block{T: "field", Type: "password", Name: "key", Label: f.Label + " key", Required: true})
		}
		kids = append(kids, Block{T: "field", Type: "text", Name: "name", Label: "Name (optional)"}, Block{T: "button", Text: "Connect"})
		out = append(out, Block{T: "panel", Children: []Block{postForm("/setup/app", kids...)}})
	}
	return out
}

// arrHookBlocks: instant updates from Sonarr and Radarr, with Turn on buttons.
func arrHookBlocks(hooks []arrHookRow, address string) []Block {
	out := []Block{{T: "h", Level: 1, Text: "Instant updates from Sonarr and Radarr"}}
	if len(hooks) == 0 {
		out = append(out, Block{T: "p", Cls: "muted", Runs: []Run{{Text: "No Sonarr or Radarr is connected.", Cls: "muted"}}})
	}
	for _, h := range hooks {
		state, cls, label := "Off", "muted small", "Turn on"
		switch h.State {
		case "on":
			state, cls, label = "✓ On", "ok small", ""
		case "moved":
			state, cls, label = "Set up for an older address", "bad small", "Update it"
		case "error":
			state, cls, label = h.Problem, "bad small", ""
		}
		kids := []Block{{T: "h", Level: 2, Text: h.Instance}, {T: "p", Cls: cls, Runs: []Run{{Text: state, Cls: cls}}}}
		if label != "" {
			kids = append(kids, postForm("/setup/arr/hooks", hidden("instance", h.Instance), Block{T: "button", Text: label}))
		}
		if h.State != "on" {
			kids = append(kids, Block{T: "details", Text: "Add it by hand instead", Children: []Block{
				{T: "p", Cls: "small", Runs: []Run{{Text: "In " + h.Instance + ": Settings, Connect, add a Webhook with this address.", Cls: "small"}}},
				{T: "pre", Text: h.URL}}})
		}
		out = append(out, Block{T: "panel", Children: kids})
	}
	return append(out, Block{T: "p", Cls: "muted small", Runs: []Run{{Text: "They will call " + address + ". Change that under Private address on Setup.", Cls: "muted small"}}})
}

// blocksFilter is the Settings page's filter. The website filters with its
// script; for the apps the server leaves out the rows that don't match.
type blocksFilter struct{ Level, App string }

func (f blocksFilter) on() bool { return (f.Level != "" && f.Level != "all") || f.App != "" }

// prune removes setting rows that don't match, and groups left empty. The
// groups that stay are opened, so what was asked for shows at once.
func (f blocksFilter) prune(root *html.Node) {
	if !f.on() {
		return
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		for k := n.FirstChild; k != nil; {
			next := k.NextSibling
			if k.Type == html.ElementNode && k.Data == "tr" && hasAttr(k, "data-level") {
				if (f.Level != "" && f.Level != "all" && attr(k, "data-level") != f.Level) || (f.App != "" && attr(k, "data-app") != f.App) {
					n.RemoveChild(k)
				}
			} else {
				walk(k)
				if k.Type == html.ElementNode && k.Data == "details" && hasClass(k, "panel") {
					if find(k, func(r *html.Node) bool { return r.Data == "tr" && hasAttr(r, "data-level") }) == nil {
						n.RemoveChild(k)
					} else if !hasAttr(k, "open") {
						k.Attr = append(k.Attr, html.Attribute{Key: "open"})
					}
				}
			}
			k = next
		}
	}
	walk(root)
}

// settingsFilter is the Settings filter as a small form the apps send.
func (c *conv) settingsFilter(n *html.Node) Block {
	app := Block{T: "field", Type: "select", Name: "app", Label: "For", Value: c.filter.App}
	if sel := find(n, func(k *html.Node) bool { return attr(k, "id") == "settings-app" }); sel != nil {
		app.Options = optionsOf(sel)
	}
	level := Block{T: "field", Type: "select", Name: "level", Label: "Show", Value: c.filter.Level}
	for _, b := range findAll(n, func(k *html.Node) bool { return hasAttr(k, "data-filter") }) {
		level.Options = append(level.Options, Option{Value: attr(b, "data-filter"), Label: squeeze(plainText(b, false))})
	}
	if level.Value == "" {
		level.Value = "all"
	}
	for i := range app.Options {
		app.Options[i].Selected = app.Options[i].Value == app.Value
	}
	for i := range level.Options {
		level.Options[i].Selected = level.Options[i].Value == level.Value
	}
	return Block{T: "form", Action: "/settings", Method: "get", Children: []Block{app, level, {T: "button", Text: "Show"}}}
}

func findAll(n *html.Node, ok func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(k *html.Node) {
		if k.Type == html.ElementNode && ok(k) {
			out = append(out, k)
		}
		for c := k.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

// copyTarget: a button that copies an element's text with the clipboard
// script ("getElementById('feed')") gives that element's id.
func copyTarget(n *html.Node) string {
	js := attr(n, "onclick")
	if !strings.Contains(js, "clipboard") {
		return ""
	}
	i := strings.Index(js, "getElementById(")
	if i < 0 {
		return ""
	}
	rest := js[i+len("getElementById("):]
	if len(rest) < 2 {
		return ""
	}
	q := rest[0]
	j := strings.IndexByte(rest[1:], q)
	if j < 0 {
		return ""
	}
	return rest[1 : 1+j]
}

func rootOf(n *html.Node) *html.Node {
	for n.Parent != nil {
		n = n.Parent
	}
	return n
}
