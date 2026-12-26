package web

import (
	"encoding/json"
	"strings"
	"testing"
)

// The website's tabs show one part of a page at a time with its script. The
// apps get the parts as folds with the tabs' names, not a dead row of words.
func TestTabsBecomeFolds(t *testing.T) {
	doc := `<main><h1>N</h1><nav class="nsec-nav"><a href="#here">Here</a><a href="#apps">Your apps</a><a href="#add">+ Add connection</a></nav>
<div class="nsec" id="here"><section class="panel"><p>one</p></section></div>
<div class="nsec" id="apps"><section class="panel"><p>two</p></section></div>
<div class="nsec" id="webhooks"><section class="panel"><h2>Webhooks</h2><p>three</p></section></div>
<div class="nsec" id="add"><section class="panel"><p>pick</p><div class="nadd"><a href="#webhooks">Webhook</a></div></section></div></main>`
	b, err := pageBlocks([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 4 || b[1].Text != "Here" || !b[1].Open || b[2].Text != "Your apps" || b[2].Open || b[3].Text != "Add connection" {
		raw, _ := json.Marshal(b)
		t.Fatalf("%s", raw)
	}
	if k := b[3].Children; len(k) != 2 || k[1].T != "details" || k[1].Text != "Webhooks" || k[1].Open {
		t.Errorf("a service not set up belongs under Add connection: %+v", k)
	}
	b, _ = pageBlocks([]byte(`<main><nav class="tabs"><a href="#a1" data-tab="a">Apps</a><a href="#all-settings" data-tab="all">All settings</a></nav>
<div class="tabpane" data-pane="a"><p>x</p></div><div class="tabpane" data-pane="all"><p>y</p></div></main>`))
	if len(b) != 2 || b[0].Text != "Apps" || b[1].Text != "All settings" {
		t.Errorf("settings: %+v", b)
	}
}

func TestLabelsNameListsAndEmptyTables(t *testing.T) {
	doc := `<main><form method="post" action="/x"><label><input type="radio" name="m" value="a"> Auto <span class="muted small">follow my device</span></label>
<label><input type="radio" name="m" value="b"> Everything <span class="muted small">(recommended)</span></label>
<input name="u" aria-label="Who"><datalist id="d"><option value="stray">stray</option></datalist></form>
<table><thead><tr><th>A</th><th>B</th></tr></thead><tbody><tr><td colspan="2" class="muted">None yet.</td></tr></tbody></table></main>`
	b, err := pageBlocks([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	s := string(raw)
	for _, want := range []string{`"label":"Auto · follow my device"`, `"label":"Everything (recommended)"`, `"text":"None yet."`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	for _, no := range []string{"stray", `"t":"table"`} {
		if strings.Contains(s, no) {
			t.Errorf("%s should not be there: %s", no, s)
		}
	}
}
