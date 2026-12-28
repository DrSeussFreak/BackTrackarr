package web

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// The apps draw every website page natively. Pages with their own app view
// send their data (pagejson.go); every other page is sent as blocks: the
// page's own HTML, already drawn for this person, turned into headings,
// text, tables, forms, fields and buttons that the apps draw with their own
// controls. The blocks carry only what the web page shows, so nothing leaks
// that the page itself would not show.

// Block is one piece of a page. T says which:
// h, p, panel, details, table, cell, list, form, field, button, link, img, pre, hr.
type Block struct {
	T        string    `json:"t"`
	Level    int       `json:"level,omitempty"`
	Text     string    `json:"text,omitempty"`
	Runs     []Run     `json:"runs,omitempty"`
	Cls      string    `json:"cls,omitempty"`
	Href     string    `json:"href,omitempty"`
	Src      string    `json:"src,omitempty"`
	Open     bool      `json:"open,omitempty"`
	Children []Block   `json:"children,omitempty"`
	Head     []string  `json:"head,omitempty"`
	Rows     [][]Block `json:"rows,omitempty"`
	Items    [][]Block `json:"items,omitempty"`

	// form
	ID        string `json:"id,omitempty"`
	Action    string `json:"action,omitempty"`
	Method    string `json:"method,omitempty"`
	Multipart bool   `json:"multipart,omitempty"`
	Confirm   string `json:"confirm,omitempty"`

	// field and button
	Form        string   `json:"form,omitempty"` // the form="" attribute: belongs to that form
	Type        string   `json:"type,omitempty"`
	Name        string   `json:"name,omitempty"`
	Value       string   `json:"value,omitempty"`
	Label       string   `json:"label,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Checked     bool     `json:"checked,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Disabled    bool     `json:"disabled,omitempty"`
	Multiple    bool     `json:"multiple,omitempty"`
	Min         string   `json:"min,omitempty"`
	Max         string   `json:"max,omitempty"`
	Step        string   `json:"step,omitempty"`
	Accept      string   `json:"accept,omitempty"`
	Options     []Option `json:"options,omitempty"`
	Style       string   `json:"style,omitempty"` // buttons and links: ghost, bad, link
	Act         string   `json:"act,omitempty"`   // a button the apps run themselves: "plex" (Plex sign-in)
}

// Run is a stretch of text in a paragraph.
type Run struct {
	Text string `json:"text"`
	B    bool   `json:"b,omitempty"`
	I    bool   `json:"i,omitempty"`
	Code bool   `json:"code,omitempty"`
	Href string `json:"href,omitempty"`
	Cls  string `json:"cls,omitempty"`
}

// Option is one choice of a select.
type Option struct {
	Value    string `json:"value"`
	Label    string `json:"label"`
	Group    string `json:"group,omitempty"`
	Selected bool   `json:"selected,omitempty"`
}

// renderBlocks draws the page as HTML, as for a browser, and sends its main
// part as blocks.
func (s *Server) renderBlocks(w http.ResponseWriter, page string, data M) {
	t, _, _ := s.themeFor(context.Background(), themeUserOf(w))
	hidden := hiddenList(s.withDenied(context.Background(), themeUserOf(w), hideSet(t.Hidden)))
	if s.permsFor(context.Background(), themeUserOf(w)).can("health") {
		data["Alerts"] = s.eng.Alerts(context.Background())
	}
	setDisplayNames(s.eng.DisplayNames(context.Background()))
	s.themeLayout(w, data)
	var buf bytes.Buffer
	if err := s.tmpl[page].ExecuteTemplate(&buf, "layout", data); err != nil {
		s.log.Error("render", "page", page, "err", err)
		jsonError(w, http.StatusInternalServerError, "This page could not be drawn.")
		return
	}
	filter, _ := data["BlocksFilter"].(blocksFilter)
	blocks, err := pageBlocksFiltered(buf.Bytes(), filter)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, err.Error())
		return
	}
	title, _ := data["Title"].(string)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"page": page, "Title": title, "Blocks": blocks, "Hidden": hidden})
}

// pageBlocks turns a page's <main> into blocks.
func pageBlocks(doc []byte) ([]Block, error) { return pageBlocksFiltered(doc, blocksFilter{}) }

func pageBlocksFiltered(doc []byte, filter blocksFilter) ([]Block, error) {
	root, err := html.Parse(bytes.NewReader(doc))
	if err != nil {
		return nil, err
	}
	main := find(root, func(n *html.Node) bool { return n.DataAtom == atom.Main })
	if main == nil {
		main = find(root, func(n *html.Node) bool { return n.DataAtom == atom.Body })
	}
	if main == nil {
		return []Block{}, nil
	}
	filter.prune(main)
	c := &conv{labels: map[string]string{}, filter: filter}
	c.collectLabels(main)
	if !filter.on() { // the filter shows one part only, already picked out
		c.tabs = pageTabs(main)
	}
	out := c.children(main, "")
	if out == nil {
		out = []Block{}
	}
	return filter.startAtSettings(out), nil
}

// startAtSettings: with the Settings filter on, the apps' page starts at the
// settings asked for, under the page title, instead of at the top of the
// page, where the change couldn't be seen.
func (f blocksFilter) startAtSettings(out []Block) []Block {
	if !f.on() {
		return out
	}
	for i, b := range out {
		if b.ID == "all-settings" {
			var head []Block
			if out[0].T == "h" && out[0].Level == 1 {
				head = append(head, out[0])
			}
			return append(head, out[i:]...)
		}
	}
	return out
}

// tabNav is a row of tabs that switches between parts of the same page.
func tabNav(n *html.Node) bool {
	if n.DataAtom != atom.Nav || (!hasClass(n, "tabs") && !hasClass(n, "nsec-nav")) {
		return false
	}
	a := find(n, func(k *html.Node) bool { return k.DataAtom == atom.A })
	return a != nil && strings.HasPrefix(attr(a, "href"), "#")
}

// pageTabs reads the names off such a row. The website shows one part at a
// time with its script; the apps get each part as a fold with the tab's name.
func pageTabs(main *html.Node) map[string]string {
	nav := find(main, tabNav)
	if nav == nil {
		return nil
	}
	out := map[string]string{}
	for _, a := range findAll(nav, func(k *html.Node) bool { return k.DataAtom == atom.A }) {
		id := attr(a, "data-tab")
		if id == "" {
			id = strings.TrimPrefix(attr(a, "href"), "#")
		}
		out[id] = strings.TrimPrefix(summaryText(a), "+ ")
	}
	return out
}

// partOf is the tab a part of the page belongs to, or "".
func (c *conv) partOf(n *html.Node) string {
	switch {
	case c.tabs == nil:
		return ""
	case hasClass(n, "tabpane"):
		return c.tabs[attr(n, "data-pane")]
	case hasClass(n, "nsec"):
		return c.tabs[attr(n, "id")]
	}
	return ""
}

type conv struct {
	labels map[string]string // label text by the id of its control (<label for=…>)
	tabs   map[string]string // the page's own tabs: what each part of the page is called, by its id
	parts  int               // how many of those parts are drawn so far
	extra  []Block           // parts with no tab yet, kept for the Add connection part
	inForm int               // how many forms the walk is inside
	filter blocksFilter      // what the Settings page's filter shows
}

func find(n *html.Node, ok func(*html.Node) bool) *html.Node {
	if ok(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := find(c, ok); f != nil {
			return f
		}
	}
	return nil
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func hasClass(n *html.Node, name string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == name {
			return true
		}
	}
	return false
}

// textClasses keeps the classes that change how text reads.
func textClasses(n *html.Node) string {
	var keep []string
	for _, c := range strings.Fields(attr(n, "class")) {
		switch c {
		case "muted", "small", "warn", "bad", "ok", "flash", "alert", "error", "good", "tag", "mono", "empty":
			keep = append(keep, c)
		}
	}
	return strings.Join(keep, " ")
}

// skipped: decoration, scripts and anything the page itself keeps hidden.
func skipped(n *html.Node) bool {
	if n.Type == html.CommentNode {
		return true
	}
	if n.Type != html.ElementNode {
		return false
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Template, atom.Noscript, atom.Svg, atom.Canvas, atom.Link, atom.Meta, atom.Iframe, atom.Dialog, atom.Datalist:
		return true
	}
	if tabNav(n) { // its tabs name the folds instead (pageTabs)
		return true
	}
	if hasAttr(n, "hidden") || attr(n, "aria-hidden") == "true" || hasClass(n, "jump") { // links down the same page do nothing in an app
		return true
	}
	st := strings.ReplaceAll(attr(n, "style"), " ", "")
	return strings.Contains(st, "display:none")
}

func (c *conv) collectLabels(n *html.Node) {
	if n.Type == html.ElementNode && n.DataAtom == atom.Label {
		if f := attr(n, "for"); f != "" {
			c.labels[f] = labelText(n)
		}
	}
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		c.collectLabels(k)
	}
}

// plainText is the visible text under n. noControls leaves out the text of
// selects, textareas and buttons inside it (a label's own words only).
func plainText(n *html.Node, noControls bool) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if skipped(n) {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			return
		}
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.Select, atom.Textarea, atom.Button, atom.Option:
				if noControls {
					return
				}
			case atom.Br:
				b.WriteString(" ")
			}
			if hasClass(n, "visually-hidden") && !noControls {
				return
			}
		}
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			walk(k)
		}
	}
	walk(n)
	return b.String()
}

// summaryText is a fold's own words: its title, then what it is set to now
// ("Limits · 20 files a day"), which the page only sets apart by its looks.
func summaryText(n *html.Node) string {
	var title, state strings.Builder
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if k.Type == html.ElementNode && k.DataAtom == atom.Span && (hasClass(k, "small") || hasClass(k, "tag")) {
			state.WriteString(plainText(k, true) + " ")
			continue
		}
		title.WriteString(plainText(k, true))
	}
	t, s := squeeze(title.String()), squeeze(state.String())
	if t == "" || s == "" {
		return t + s
	}
	return strings.TrimSuffix(t, " ·") + " · " + s
}

// labelText is a label's own words, with the small explanation some have after
// them set apart: "Auto · follow my device".
func labelText(n *html.Node) string {
	hint := find(n, func(k *html.Node) bool {
		return k.DataAtom == atom.Span && hasClass(k, "small") && hasClass(k, "muted")
	})
	if hint == nil {
		return squeeze(plainText(n, true))
	}
	const mark = "\x00"
	first := &html.Node{Type: html.TextNode, Data: mark}
	hint.InsertBefore(first, hint.FirstChild)
	before, after, _ := strings.Cut(plainText(n, true), mark)
	hint.RemoveChild(first)
	before, after = squeeze(before), squeeze(after)
	if before == "" || after == "" || strings.HasPrefix(after, "(") || strings.HasPrefix(after, "·") {
		return squeeze(before + " " + after)
	}
	return before + " · " + after
}

// headingText is a heading's own words, without its buttons and links-as-buttons.
func headingText(n *html.Node) string {
	var b strings.Builder
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if k.Type == html.ElementNode && (isBlock(k) || hasBlockChild(k)) {
			continue
		}
		if k.Type == html.TextNode {
			b.WriteString(k.Data)
		} else {
			b.WriteString(plainText(k, true))
		}
	}
	return b.String()
}

// joinCls joins class lists, each class once.
func joinCls(parts ...string) string {
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		for _, c := range strings.Fields(p) {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return strings.Join(out, " ")
}

func squeeze(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// block elements start a new block; everything else flows as text.
func isBlock(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.DataAtom {
	case atom.Div, atom.Section, atom.Article, atom.Aside, atom.Main, atom.Header, atom.Footer, atom.Nav,
		atom.Fieldset, atom.Figure, atom.Ul, atom.Ol, atom.Li, atom.Dl, atom.Dt, atom.Dd, atom.Table,
		atom.Form, atom.Details, atom.Summary, atom.P, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6,
		atom.Pre, atom.Hr, atom.Blockquote, atom.Input, atom.Select, atom.Textarea, atom.Button, atom.Img,
		atom.Legend, atom.Progress, atom.Meter, atom.Tr, atom.Td, atom.Th, atom.Thead, atom.Tbody, atom.Tfoot:
		return true
	case atom.A:
		return isButtonLink(n)
	case atom.Label:
		return containsControl(n)
	}
	return false
}

func isButtonLink(n *html.Node) bool {
	return n.DataAtom == atom.A && hasClass(n, "btn")
}

func containsControl(n *html.Node) bool {
	return find(n, func(k *html.Node) bool {
		if k == n || k.Type != html.ElementNode {
			return false
		}
		switch k.DataAtom {
		case atom.Input, atom.Select, atom.Textarea:
			return attr(k, "type") != "hidden" || k.DataAtom != atom.Input
		}
		return false
	}) != nil
}

// hasBlockChild says whether any child (through inline wrappers) is a block.
func hasBlockChild(n *html.Node) bool {
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if skipped(k) {
			continue
		}
		if isBlock(k) {
			return true
		}
		if k.Type == html.ElementNode && hasBlockChild(k) {
			return true
		}
	}
	return false
}

// children turns n's children into blocks. cls is passed down to loose text.
func (c *conv) children(n *html.Node, cls string) []Block {
	var out []Block
	var runs []Run
	flush := func() {
		runs = trimRuns(runs)
		if len(runs) > 0 {
			out = append(out, Block{T: "p", Runs: runs, Cls: cls})
		}
		runs = nil
	}
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if skipped(k) || (n.DataAtom == atom.Details && k.DataAtom == atom.Summary) { // a fold's summary is its title
			continue
		}
		if bs, ok := c.scripted(k); ok {
			flush()
			out = append(out, bs...)
			continue
		}
		if isBlock(k) || (k.Type == html.ElementNode && hasBlockChild(k)) {
			flush()
			out = append(out, c.block(k, cls)...)
			continue
		}
		runs = append(runs, c.inline(k, Run{Cls: cls})...)
	}
	flush()
	return out
}

// inline turns inline content into text runs, carrying the style down.
func (c *conv) inline(n *html.Node, style Run) []Run {
	if skipped(n) {
		return nil
	}
	if n.Type == html.TextNode {
		t := strings.Join(strings.FieldsFunc(n.Data, unicode.IsSpace), " ")
		if t == "" {
			if strings.TrimSpace(n.Data) == "" && n.Data != "" {
				t = " "
			} else {
				return nil
			}
		} else {
			if unicode.IsSpace(rune(n.Data[0])) {
				t = " " + t
			}
			if unicode.IsSpace(rune(n.Data[len(n.Data)-1])) {
				t += " "
			}
		}
		style.Text = t
		return []Run{style}
	}
	if n.Type != html.ElementNode {
		return nil
	}
	if hasClass(n, "visually-hidden") {
		return nil
	}
	switch n.DataAtom {
	case atom.Br:
		style.Text = "\n"
		return []Run{style}
	case atom.B, atom.Strong:
		style.B = true
	case atom.I, atom.Em:
		style.I = true
	case atom.Code, atom.Kbd, atom.Samp:
		style.Code = true
	case atom.A:
		if h := attr(n, "href"); h != "" && !strings.HasPrefix(h, "javascript:") && !strings.HasPrefix(h, "#") {
			style.Href = h
		}
	case atom.Img:
		return nil
	}
	if k := textClasses(n); k != "" {
		style.Cls = joinCls(style.Cls, k)
	}
	var out []Run
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		out = append(out, c.inline(k, style)...)
	}
	return out
}

// trimRuns joins runs that look the same and trims the ends.
func trimRuns(in []Run) []Run {
	var out []Run
	for _, r := range in {
		if n := len(out); n > 0 {
			p := &out[n-1]
			if p.B == r.B && p.I == r.I && p.Code == r.Code && p.Href == r.Href && p.Cls == r.Cls {
				p.Text += r.Text
				continue
			}
		}
		out = append(out, r)
	}
	for i := range out {
		for strings.Contains(out[i].Text, "  ") {
			out[i].Text = strings.ReplaceAll(out[i].Text, "  ", " ")
		}
	}
	for len(out) > 0 && strings.TrimSpace(out[0].Text) == "" {
		out = out[1:]
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1].Text) == "" {
		out = out[:len(out)-1]
	}
	if len(out) > 0 {
		out[0].Text = strings.TrimLeft(out[0].Text, " ")
		out[len(out)-1].Text = strings.TrimRight(out[len(out)-1].Text, " ")
	}
	return out
}

// block turns one block element into blocks.
func (c *conv) block(n *html.Node, cls string) []Block {
	if n.Type != html.ElementNode {
		return nil
	}
	own := joinCls(cls, textClasses(n))
	switch n.DataAtom {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		t := squeeze(headingText(n))
		if t == "" {
			return nil
		}
		level := int(n.Data[1] - '0')
		out := []Block{{T: "h", Level: level, Text: t, ID: attr(n, "id")}}
		// Buttons and links inside a heading (a heading's own actions).
		for k := n.FirstChild; k != nil; k = k.NextSibling {
			if k.Type == html.ElementNode && (isBlock(k) || hasBlockChild(k)) {
				out = append(out, c.block(k, cls)...)
			}
		}
		return out
	case atom.Hr:
		return []Block{{T: "hr"}}
	case atom.Pre:
		return []Block{{T: "pre", Text: strings.Trim(plainText(n, false), "\n")}}
	case atom.Img:
		src := attr(n, "src")
		if src == "" || hasClass(n, "hero-bg") || strings.HasPrefix(src, "data:") {
			return nil
		}
		return []Block{{T: "img", Src: src, Text: attr(n, "alt")}}
	case atom.Progress, atom.Meter:
		if v := attr(n, "value"); v != "" {
			return []Block{{T: "field", Type: "progress", Value: v, Max: attr(n, "max")}}
		}
		return nil
	case atom.A:
		h := attr(n, "href")
		t := squeeze(plainText(n, false))
		if t == "" || h == "" {
			return nil
		}
		return []Block{{T: "link", Href: h, Text: t, Style: buttonStyle(n)}}
	case atom.Details:
		var sum string
		if s := find(n, func(k *html.Node) bool { return k.DataAtom == atom.Summary }); s != nil {
			sum = summaryText(s)
		}
		b := Block{T: "details", Text: sum, Open: hasAttr(n, "open"), ID: attr(n, "id")}
		b.Children = c.children(n, own)
		return []Block{b}
	case atom.Summary, atom.Legend:
		t := squeeze(plainText(n, true))
		if t == "" {
			return nil
		}
		return []Block{{T: "h", Level: 3, Text: t}}
	case atom.Table:
		return c.table(n, own)
	case atom.Ul, atom.Ol, atom.Dl:
		return c.list(n, own)
	case atom.Form:
		return []Block{c.form(n, own)}
	case atom.Input, atom.Select, atom.Textarea:
		if f, ok := c.field(n, ""); ok {
			return []Block{f}
		}
		return nil
	case atom.Button:
		if b, ok := c.button(n); ok {
			return []Block{b}
		}
		return nil
	case atom.Label:
		return c.label(n)
	case atom.Section, atom.Fieldset, atom.Article, atom.Aside:
		kids := c.children(n, own)
		if len(kids) == 0 {
			return nil
		}
		if n.DataAtom == atom.Fieldset || hasClass(n, "panel") || n.DataAtom == atom.Section {
			return []Block{{T: "panel", ID: attr(n, "id"), Children: kids, Cls: textClasses(n)}}
		}
		return kids
	case atom.Div:
		if hasClass(n, "nadd") && c.tabs != nil { // its links open the parts below, which are here as folds
			return nil
		}
		if c.tabs != nil && hasClass(n, "nsec") && c.partOf(n) == "" {
			// A service not set up yet: on the website it opens from Add
			// connection, so that is where its fold goes.
			if h := find(n, func(k *html.Node) bool { return k.DataAtom == atom.H2 }); h != nil {
				if kids := c.children(n, own); len(kids) > 0 {
					c.extra = append(c.extra, Block{T: "details", Text: squeeze(headingText(h)), ID: attr(n, "id"), Children: kids})
				}
				return nil
			}
		}
		if name := c.partOf(n); name != "" {
			kids := c.children(n, own)
			if attr(n, "id") == "add" {
				kids = append(kids, c.extra...)
				c.extra = nil
			}
			if len(kids) == 0 {
				return nil
			}
			c.parts++
			return []Block{{T: "details", Text: name, ID: attr(n, "id"), Open: c.parts == 1, Children: kids}}
		}
		if hasClass(n, "panel") || hasClass(n, "card") || hasClass(n, "flash") {
			kids := c.children(n, own)
			if len(kids) == 0 {
				return nil
			}
			return []Block{{T: "panel", ID: attr(n, "id"), Children: kids, Cls: textClasses(n)}}
		}
	}
	return c.wrap(n, own)
}

// wrap is a plain container: its contents, as blocks.
func (c *conv) wrap(n *html.Node, cls string) []Block {
	if n.Type == html.TextNode {
		runs := trimRuns(c.inline(n, Run{Cls: cls}))
		if len(runs) == 0 {
			return nil
		}
		return []Block{{T: "p", Runs: runs, Cls: cls}}
	}
	if n.Type != html.ElementNode {
		return nil
	}
	if !isBlock(n) && !hasBlockChild(n) {
		runs := trimRuns(c.inline(n, Run{Cls: cls}))
		if len(runs) == 0 {
			return nil
		}
		return []Block{{T: "p", Runs: runs, Cls: cls}}
	}
	if !isBlock(n) || n.DataAtom == atom.Div || n.DataAtom == atom.P || n.DataAtom == atom.Nav ||
		n.DataAtom == atom.Header || n.DataAtom == atom.Footer || n.DataAtom == atom.Main ||
		n.DataAtom == atom.Figure || n.DataAtom == atom.Blockquote || n.DataAtom == atom.Li ||
		n.DataAtom == atom.Dd || n.DataAtom == atom.Dt || n.DataAtom == atom.Td || n.DataAtom == atom.Th ||
		n.DataAtom == atom.Tr || n.DataAtom == atom.Tbody || n.DataAtom == atom.Thead || n.DataAtom == atom.Tfoot {
		return c.children(n, joinCls(cls, textClasses(n)))
	}
	return c.block(n, cls)
}

func buttonStyle(n *html.Node) string {
	var s []string
	for _, k := range []string{"ghost", "bad", "danger", "link"} {
		if hasClass(n, k) {
			if k == "danger" {
				k = "bad"
			}
			s = append(s, k)
		}
	}
	return strings.Join(s, " ")
}

func (c *conv) table(n *html.Node, cls string) []Block {
	b := Block{T: "table", Cls: cls}
	var rows []*html.Node
	var walk func(*html.Node)
	walk = func(k *html.Node) {
		for r := k.FirstChild; r != nil; r = r.NextSibling {
			if skipped(r) || r.Type != html.ElementNode {
				continue
			}
			switch r.DataAtom {
			case atom.Thead:
				for tr := r.FirstChild; tr != nil; tr = tr.NextSibling {
					if tr.DataAtom == atom.Tr {
						for th := tr.FirstChild; th != nil; th = th.NextSibling {
							if th.DataAtom == atom.Th || th.DataAtom == atom.Td {
								b.Head = append(b.Head, squeeze(plainText(th, true)))
							}
						}
					}
				}
			case atom.Tbody, atom.Tfoot:
				walk(r)
			case atom.Tr:
				rows = append(rows, r)
			}
		}
	}
	walk(n)
	if len(rows) == 1 { // nothing to list: one cell across the whole table says so
		if td := onlyCell(rows[0]); td != nil && hasAttr(td, "colspan") {
			return c.children(td, joinCls(cls, textClasses(td)))
		}
	}
	for _, tr := range rows {
		var row []Block
		allTH := true
		for td := tr.FirstChild; td != nil; td = td.NextSibling {
			if td.Type != html.ElementNode || (td.DataAtom != atom.Td && td.DataAtom != atom.Th) || skipped(td) {
				continue
			}
			if td.DataAtom != atom.Th {
				allTH = false
			}
			row = append(row, Block{T: "cell", Children: c.children(td, textClasses(td)), Cls: textClasses(td)})
		}
		if len(row) == 0 {
			continue
		}
		if allTH && len(b.Head) == 0 && len(b.Rows) == 0 {
			for _, cell := range row {
				b.Head = append(b.Head, cellText(cell))
			}
			continue
		}
		b.Rows = append(b.Rows, row)
	}
	return []Block{b}
}

// onlyCell is a row's cell when it has just one.
func onlyCell(tr *html.Node) *html.Node {
	cells := findAll(tr, func(k *html.Node) bool { return k.DataAtom == atom.Td || k.DataAtom == atom.Th })
	if len(cells) != 1 {
		return nil
	}
	return cells[0]
}

func cellText(b Block) string {
	var s []string
	for _, k := range b.Children {
		if k.Text != "" {
			s = append(s, k.Text)
		}
		for _, r := range k.Runs {
			s = append(s, r.Text)
		}
	}
	return squeeze(strings.Join(s, " "))
}

func (c *conv) list(n *html.Node, cls string) []Block {
	b := Block{T: "list", Cls: cls}
	if n.DataAtom == atom.Ol {
		b.Style = "ol"
	}
	var dt []Block
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if skipped(k) || k.Type != html.ElementNode {
			continue
		}
		switch k.DataAtom {
		case atom.Li:
			if item := c.children(k, joinCls(cls, textClasses(k))); len(item) > 0 {
				b.Items = append(b.Items, item)
			}
		case atom.Dt:
			dt = c.children(k, cls)
			for i := range dt {
				for j := range dt[i].Runs {
					dt[i].Runs[j].B = true
				}
			}
		case atom.Dd:
			b.Items = append(b.Items, append(dt, c.children(k, cls)...))
			dt = nil
		case atom.Div: // <dl><div><dt><dd></div>
			var item []Block
			for g := k.FirstChild; g != nil; g = g.NextSibling {
				if g.Type == html.ElementNode && !skipped(g) {
					part := c.children(g, cls)
					if g.DataAtom == atom.Dt {
						for i := range part {
							for j := range part[i].Runs {
								part[i].Runs[j].B = true
							}
						}
					}
					item = append(item, part...)
				}
			}
			if len(item) > 0 {
				b.Items = append(b.Items, item)
			}
		}
	}
	if len(b.Items) == 0 {
		return nil
	}
	return []Block{b}
}

func (c *conv) form(n *html.Node, cls string) Block {
	method := strings.ToLower(attr(n, "method"))
	if method == "" {
		method = "get"
	}
	b := Block{T: "form", ID: attr(n, "id"), Action: attr(n, "action"), Method: method,
		Multipart: strings.Contains(attr(n, "enctype"), "multipart"), Confirm: confirmText(attr(n, "onsubmit"), n)}
	if method == "get" {
		// The apps up to Android 2.11.1 and Mac 2.5 put the choices after the
		// "#part", where they never reached the server: no search found anything.
		b.Action, _, _ = strings.Cut(b.Action, "#")
	}
	c.inForm++
	b.Children = c.children(n, cls)
	c.inForm--
	return b
}

func (c *conv) label(n *html.Node) []Block {
	words := labelText(n)
	var out []Block
	var fields []*html.Node
	var walk func(*html.Node)
	walk = func(k *html.Node) {
		for g := k.FirstChild; g != nil; g = g.NextSibling {
			if skipped(g) || g.Type != html.ElementNode {
				continue
			}
			switch g.DataAtom {
			case atom.Input, atom.Select, atom.Textarea:
				fields = append(fields, g)
			case atom.Button:
				if b, ok := c.button(g); ok {
					out = append(out, b)
				}
			default:
				walk(g)
			}
		}
	}
	walk(n)
	var res []Block
	for i, f := range fields {
		lbl := ""
		if i == 0 || len(fields) == 1 {
			lbl = words
		}
		if fb, ok := c.field(f, lbl); ok {
			res = append(res, fb)
		}
	}
	if len(res) == 0 && words != "" {
		res = append(res, Block{T: "p", Runs: []Run{{Text: words}}, Cls: textClasses(n)})
	}
	return append(res, out...)
}

func (c *conv) field(n *html.Node, label string) (Block, bool) {
	typ := strings.ToLower(attr(n, "type"))
	switch n.DataAtom {
	case atom.Select:
		typ = "select"
	case atom.Textarea:
		typ = "textarea"
	}
	if typ == "" {
		typ = "text"
	}
	if typ == "submit" || typ == "image" {
		return Block{T: "button", Name: attr(n, "name"), Value: attr(n, "value"), Text: or(attr(n, "value"), "Submit"),
			Style: buttonStyle(n), Form: attr(n, "form"), Action: attr(n, "formaction"), Confirm: confirmText(attr(n, "onclick"), n)}, true
	}
	if typ == "button" || typ == "reset" {
		return Block{}, false
	}
	b := Block{T: "field", Type: typ, Name: attr(n, "name"), ID: attr(n, "id"), Form: attr(n, "form"),
		Placeholder: attr(n, "placeholder"), Required: hasAttr(n, "required"), Disabled: hasAttr(n, "disabled"),
		Multiple: hasAttr(n, "multiple"), Min: or(attr(n, "min"), attr(n, "minlength")), Max: or(attr(n, "max"), attr(n, "maxlength")),
		Step: attr(n, "step"), Accept: attr(n, "accept")}
	if b.Name == "" && typ != "hidden" {
		return Block{}, false // drawn by the page's script only
	}
	if label == "" {
		label = c.labels[b.ID]
	}
	if label == "" {
		label = or(attr(n, "aria-label"), attr(n, "title"))
	}
	b.Label = label
	switch typ {
	case "select":
		b.Options = optionsOf(n)
		for _, o := range b.Options {
			if o.Selected {
				b.Value = o.Value
				break
			}
		}
		if b.Value == "" && len(b.Options) > 0 && !b.Multiple {
			b.Value = b.Options[0].Value
		}
	case "textarea":
		b.Value = textareaValue(n)
	case "checkbox", "radio":
		b.Value = attr(n, "value")
		if !hasAttr(n, "value") {
			b.Value = "on"
		}
		b.Checked = hasAttr(n, "checked")
	case "password", "file":
	default:
		b.Value = attr(n, "value")
	}
	if typ == "hidden" {
		b.Label, b.Placeholder = "", ""
		if b.Name == "" {
			return Block{}, false
		}
	}
	return b, true
}

// optionsOf lists a select's choices, groups flattened.
func optionsOf(n *html.Node) []Option {
	var out []Option
	for o := n.FirstChild; o != nil; o = o.NextSibling {
		switch o.DataAtom {
		case atom.Option:
			out = append(out, option(o, ""))
		case atom.Optgroup:
			for g := o.FirstChild; g != nil; g = g.NextSibling {
				if g.DataAtom == atom.Option {
					out = append(out, option(g, attr(o, "label")))
				}
			}
		}
	}
	return out
}

func textareaValue(n *html.Node) string {
	var b strings.Builder
	for k := n.FirstChild; k != nil; k = k.NextSibling {
		if k.Type == html.TextNode {
			b.WriteString(k.Data)
		}
	}
	return strings.TrimPrefix(b.String(), "\n")
}

func option(o *html.Node, group string) Option {
	t := squeeze(plainText(o, false))
	v := attr(o, "value")
	if !hasAttr(o, "value") {
		v = t
	}
	return Option{Value: v, Label: t, Group: group, Selected: hasAttr(o, "selected")}
}

func (c *conv) button(n *html.Node) (Block, bool) {
	typ := strings.ToLower(attr(n, "type"))
	if typ == "button" || typ == "reset" || (c.inForm == 0 && attr(n, "form") == "") {
		return Block{}, false // works only with the page's script
	}
	t := squeeze(plainText(n, false))
	if t == "" {
		t = or(attr(n, "aria-label"), attr(n, "title"))
	}
	if t == "" {
		t = "Go"
	}
	return Block{T: "button", Name: attr(n, "name"), Value: attr(n, "value"), Text: t, Style: buttonStyle(n),
		Form: attr(n, "form"), Action: attr(n, "formaction"), Confirm: confirmText(attr(n, "onclick"), n),
		Disabled: hasAttr(n, "disabled"), Label: attr(n, "title")}, true
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// confirmText reads the question of an onsubmit or onclick "return
// confirm(…)": quoted text, joined with + and this.dataset values. A question
// it cannot read becomes a plain "Are you sure?".
func confirmText(js string, n *html.Node) string {
	i := strings.Index(js, "confirm(")
	if i < 0 {
		return ""
	}
	s := js[i+len("confirm("):]
	var out strings.Builder
	for {
		s = strings.TrimLeft(s, " ")
		if s == "" {
			return "Are you sure?"
		}
		switch {
		case s[0] == '\'' || s[0] == '"':
			q := s[0]
			j := 1
			for ; j < len(s) && s[j] != q; j++ {
				if s[j] == '\\' && j+1 < len(s) {
					j++
					switch s[j] {
					case 'n':
						out.WriteByte('\n')
					default:
						out.WriteByte(s[j])
					}
					continue
				}
				out.WriteByte(s[j])
			}
			if j >= len(s) {
				return "Are you sure?"
			}
			s = s[j+1:]
		case strings.HasPrefix(s, "this.dataset."):
			s = s[len("this.dataset."):]
			j := 0
			for j < len(s) && (unicode.IsLetter(rune(s[j])) || unicode.IsDigit(rune(s[j]))) {
				j++
			}
			out.WriteString(attr(n, "data-"+dataKey(s[:j])))
			s = s[j:]
		default:
			return "Are you sure?"
		}
		s = strings.TrimLeft(s, " ")
		if strings.HasPrefix(s, "+") {
			s = s[1:]
			continue
		}
		if strings.HasPrefix(s, ")") {
			return out.String()
		}
		return "Are you sure?"
	}
}

// dataKey turns a dataset name (fooBar) into its attribute name (foo-bar).
func dataKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsUpper(r) {
			b.WriteByte('-')
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}
