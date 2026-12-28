package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestPageBlocksReadsFormsTablesAndText(t *testing.T) {
	doc := `<html><body><header>top bar</header><main>
<h1>Settings <a class="btn" href="/setup">Setup</a></h1>
<p class="muted small">Saved values <b>replace</b> the <a href="/env">environment</a>.</p>
<script>if (a < b) alert(1)</script>
<div hidden><p>secret switch</p></div>
<section class="panel" id="people"><h2>People</h2>
<form method="post" action="/settings/people" data-name="Sam" onsubmit="return confirm('Remove ' + this.dataset.name + '?\n\nSure.')">
<table><thead><tr><th>Person</th><th>Show</th></tr></thead><tbody>
<tr><td><input type="hidden" name="name" value="sam"><b>sam</b></td><td><select name="choice" aria-label="Show sam"><option value="auto">Automatic</option><option value="hide" selected>Never show</option></select></td></tr>
</tbody></table>
<label class="check"><input type="checkbox" name="show_everyone" value="1" checked> Show everyone</label>
<label>Days <input type="number" name="days" min="0" value="7"></label>
<textarea name="note">
hello</textarea>
<button>Save</button> <button class="ghost bad" name="refresh" value="1" onclick="return confirm('Ask Plex?')">Ask Plex again</button>
<button type="button" class="js">Only for the script</button>
</form></section>
<form method="get" action="/autodelete#catalog"><input type="search" name="q"><button>Show</button></form>
<form id="delete-now" method="post" action="/autodelete/now"></form>
<input type="checkbox" name="id" value="4" form="delete-now"> <button id="some-script">Script only too</button>
<details open><summary>More</summary><ul><li>One</li><li>Two <code>x</code></li></ul></details>
</main></body></html>`
	b, err := pageBlocks([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	s := string(raw)
	for _, want := range []string{
		`{"t":"h","level":1,"text":"Settings"}`,
		`{"t":"link","text":"Setup","href":"/setup"}`,
		`{"text":"replace","b":true,"cls":"muted small"}`,
		`{"text":"environment","href":"/env","cls":"muted small"}`,
		`"t":"panel"`, `"id":"people"`,
		`"action":"/settings/people","method":"post","confirm":"Remove Sam?\n\nSure."`,
		`"head":["Person","Show"]`,
		`"action":"/autodelete","method":"get"`,
		`"type":"hidden","name":"name","value":"sam"`,
		`"type":"select","name":"choice","value":"hide","label":"Show sam"`,
		`"type":"checkbox","name":"show_everyone","value":"1","label":"Show everyone","checked":true`,
		`"type":"number","name":"days","value":"7","label":"Days","min":"0"`,
		`"type":"textarea","name":"note","value":"hello"`,
		`{"t":"button","text":"Save"}`,
		`{"t":"button","text":"Ask Plex again","confirm":"Ask Plex?","name":"refresh","value":"1","style":"ghost bad"}`,
		`"form":"delete-now","type":"checkbox","name":"id"`,
		`"t":"details","text":"More","open":true`,
		`{"text":"x","code":true}`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s\nin %s", want, s)
		}
	}
	for _, no := range []string{"top bar", "secret switch", "alert(1)", "Only for the script", "Script only too"} {
		if strings.Contains(s, no) {
			t.Errorf("should leave out %q", no)
		}
	}
}

func TestConfirmTextFallsBack(t *testing.T) {
	if got := confirmText("return check() && confirm(msg)", nil); got != "Are you sure?" {
		t.Errorf("got %q", got)
	}
	if got := confirmText("", nil); got != "" {
		t.Errorf("got %q", got)
	}
}

// Every page the apps used to show as a website now answers as blocks.
func TestEveryAdminPageAnswersAsBlocks(t *testing.T) {
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook-secret-token", SessionTTL: time.Hour, WatchedPercent: 80}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	h := New(cfg, st, eng, log).Handler()
	c := newClient(t, h, "10.0.4.12")
	for _, path := range []string{"/settings", "/autodelete", "/health", "/jobs", "/connections", "/appearance", "/import",
		"/sync", "/setup", "/notifications", "/security", "/encryption", "/settings/dangerous", "/history", "/library/restore",
		"/watchlist", "/recs", "/library"} {
		w := c.do("GET", path, nil, map[string]string{"Accept": "application/json", "X-View": "blocks"})
		var out struct {
			Page   string
			Title  string
			Blocks []Block
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Blocks) == 0 {
			t.Errorf("%s: %d %.300s", path, w.Code, w.Body.String())
			continue
		}
		if strings.Contains(w.Body.String(), "<script") {
			t.Errorf("%s: sends a script", path)
		}
	}
}

// A fold keeps everything the page shows in it, buttons that work through
// scripts included, and its title says what it is set to now.
func TestFoldsKeepTheirButtonsAndState(t *testing.T) {
	doc := `<main><nav class="jump"><a href="#plex">Jump</a></nav><details class="panel step" id="plex"><summary><span class="num done">✓</span> <b>Connect Plex</b> <span class="muted small">connected</span></summary>
<p>Fine</p> <button id="find-apps">Find my apps</button> loose <b>words</b></details>
<details><summary><b>Portainer</b> <span class="tag">2 to upgrade</span></summary><p>x</p></details></main>`
	b, err := pageBlocks([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	s := string(raw)
	for _, want := range []string{`"text":"✓ Connect Plex · connected"`, `"id":"plex"`, `"action":"/setup/scan"`, `"text":"Find my apps"`, `"text":"loose "`, `"text":"Portainer · 2 to upgrade"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s\nin %s", want, s)
		}
	}
	if strings.Contains(s, "Jump") {
		t.Error("links down the page do nothing in an app, so they are left out")
	}
	if strings.Count(s, "Connect Plex") != 1 {
		t.Errorf("the title belongs in the summary only: %s", s)
	}
}
