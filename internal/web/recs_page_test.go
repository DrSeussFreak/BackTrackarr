package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestRecsPageIgnoreRestoreAndLinks(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80,
		AnthropicKey: "test-key", AnthropicModel: "m", GeminiModel: "g", StreamingRegion: "US", RecRefresh: 24 * time.Hour,
		Arr: []config.ArrInstance{{Kind: "radarr", Name: "radarr"}, {Kind: "radarr", Name: "radarr2", Adult: true}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log).Handler()
	ctx := context.Background()
	run := &store.RecRun{User: "", Provider: "claude", Model: "m", Prompt: "p", Recs: []store.Rec{
		{Kind: "movie", Title: "Paths of Glory", Year: 1957, Reason: "Kubrick", Providers: []string{"YouTube TV", "Kanopy", "Magnolia Selects Amazon Channel", "Obscure Stream", "Tubi TV", "Hoopla"}},
		{Kind: "show", Title: "Red Dwarf", Year: 1988, Reason: "Sci-fi"},
	}}
	if err := st.SaveRecRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	failed := &store.RecRun{User: "", Provider: "gemini", Model: "g", Prompt: "p", Error: "Gemini is busy right now. Try again in a few minutes.", ErrorDetail: `503: {"error": "overloaded"}`}
	if err := st.SaveRecRun(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if err := st.SetKV(ctx, "ai_models|claude", `{"at":`+strconv.FormatInt(time.Now().Unix(), 10)+`,"models":[{"id":"claude-new-9","name":"Claude New 9"},{"id":"claude-mid-8","name":"Claude Mid 8"}]}`); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.0.4.1")
	body := c.get("/recs").Body.String()
	for _, want := range []string{
		`href="https://tv.youtube.com/search?q=Paths&#43;of&#43;Glory"`,
		`href="https://www.kanopy.com/search?query=Paths&#43;of&#43;Glory"`,
		`href="https://tubitv.com/search/Paths%20of%20Glory"`,
		`href="https://www.amazon.com/s?i=instant-video&amp;k=Paths&#43;of&#43;Glory"`,
		`href="https://www.justwatch.com/us/search?q=Paths&#43;of&#43;Glory"`,
		`+ 2 more`, `/recs/` + strconv.FormatInt(run.Recs[0].ID, 10) + `/ignore`,
		"Gemini is busy right now.", "Technical details", "Sources used: 3 of 4",
		`name="allow_claude"`, `<option value="claude">Claude only</option>`, `/watched" class="inline"><button`, "Claude is never used unless you tick",
		`<select name="claude_model">`, `<option value="">From Settings (m)</option>`, `<option value="claude-mid-8" >Claude Mid 8 (claude-mid-8)</option>`,
		`value="arr:radarr" checked`, `value="arr:radarr2" >`, "Refreshes on its own every 24 hours",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if strings.Contains(body, `<p class="bad small">503`) {
		t.Error("raw error text should be tucked into details")
	}

	w := c.form("/recs/"+strconv.FormatInt(run.Recs[0].ID, 10)+"/ignore", nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ignore: %d", w.Code)
	}
	body = c.get("/recs").Body.String()
	if strings.Contains(body, "Kubrick") || !strings.Contains(body, "Red Dwarf") || !strings.Contains(body, "1 title ignored or already watched, which won't be recommended") {
		t.Fatal("an ignored title should leave the list and appear under Ignored")
	}
	w = c.form("/recs/unignore", url.Values{"user": {""}, "kind": {"movie"}, "norm": {store.NormTitle("Paths of Glory")}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("restore: %d", w.Code)
	}
	if body = c.get("/recs").Body.String(); !strings.Contains(body, "Kubrick") {
		t.Fatal("a restored title should show again")
	}

	// Claude needs an explicit OK: without it nothing starts.
	w = c.form("/recs", url.Values{"user": {""}, "provider": {"claude"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("claude without OK: %d", w.Code)
	}
	if body = c.get("/recs").Body.String(); !strings.Contains(body, "Nothing was sent") {
		t.Fatal("asking for Claude without the OK should explain and send nothing")
	}
	if runs, _ := st.RecRuns(ctx, 10); len(runs) != 2 {
		t.Fatalf("a request without the OK must not run: %d runs", len(runs))
	}

	// Already watched sets a show aside without recording a single play.
	w = c.form("/recs/"+strconv.FormatInt(run.Recs[1].ID, 10)+"/watched", nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("watched: %d", w.Code)
	}
	if body = c.get("/recs").Body.String(); strings.Contains(body, "Sci-fi") || !strings.Contains(body, "already watched 20") {
		t.Fatal("an already-watched title should leave the list and show under Set aside")
	}

	// Each person sees only their own runs.
	if body = c.get("/recs?user=Someone").Body.String(); strings.Contains(body, "Red Dwarf") || !strings.Contains(body, "No recommendations yet") {
		t.Fatal("another person's page should be empty")
	}
	if w := c.form("/recs", url.Values{"user": {"x"}, "src_shown": {"1"}, "claude_model": {"claude-mid-8"}, "gemini_model": {"bad model!"}}); !strings.HasPrefix(w.Header().Get("Location"), "/recs?user=x") {
		t.Fatalf("no sources chosen should send them back: %s", w.Header().Get("Location"))
	}
	if v, _ := st.GetKV(ctx, "ai_model_choice|claude"); v != "claude-mid-8" {
		t.Fatalf("picked model not remembered: %q", v)
	}
	if v, _ := st.GetKV(ctx, "ai_model_choice|gemini"); v != "" {
		t.Fatalf("a malformed model name must be dropped: %q", v)
	}
	if body = c.get("/recs").Body.String(); !strings.Contains(body, `<option value="claude-mid-8" selected>`) {
		t.Fatal("the picked model should be selected")
	}
}
