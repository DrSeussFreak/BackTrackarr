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

func TestSettingsModelDropdowns(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	t.Cleanup(func() { config.SetOverrides(nil) })
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GEMINI_MODEL", "")
	t.Setenv("CLAUDE_MODEL", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	// No Claude key; a Gemini key with a list.
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80, GeminiKey: "gk"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log).Handler()
	ctx := context.Background()
	if err := st.SetKV(ctx, "ai_models|gemini", `{"at":`+strconv.FormatInt(time.Now().Unix(), 10)+`,"key":"`+core.AIKeyHash("gk")+
		`","models":[{"id":"gemini-9-pro","name":"Gemini 9 Pro"},{"id":"gemini-8-flash","name":"gemini-8-flash"}]}`); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.0.4.9")
	check := func(saved string, want ...string) {
		t.Helper()
		config.SetOverrides(map[string]string{"GEMINI_MODEL": saved})
		body := c.get("/settings").Body.String()
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("saved %q: page is missing %q", saved, w)
			}
		}
		for _, bad := range []string{`name="GEMINI_MODEL" type="text"`, `name="CLAUDE_MODEL" type="text"`, "typed-by-hand\" selected"} {
			if strings.Contains(body, bad) {
				t.Errorf("saved %q: page has %q", saved, bad)
			}
		}
	}
	check("auto",
		`<select id="GEMINI_MODEL" name="GEMINI_MODEL" data-model="gemini" data-ready="true"><option value="auto" selected>Recommended — gemini-9-pro</option><option value="gemini-9-pro" >Gemini 9 Pro (gemini-9-pro)</option><option value="gemini-8-flash" >gemini-8-flash</option></select>`,
		`<select id="CLAUDE_MODEL" name="CLAUDE_MODEL" data-model="claude" disabled><option value="">Add a key first</option></select>`,
		`form="ai-refresh-gemini">Refresh list</button>`, `id="ai-refresh-gemini" hidden`, `name="was_GEMINI_MODEL" value="auto"`)
	check("gemini-8-flash", `<option value="gemini-8-flash" selected>`, `name="was_GEMINI_MODEL" value="gemini-8-flash"`)
	// Something typed into the old text box that isn't a model: shown as Recommended.
	check("typed-by-hand", `<option value="auto" selected>`, `name="was_GEMINI_MODEL" value="auto"`)

	if w := c.get("/settings/ai-models"); !strings.Contains(w.Body.String(), `"label":"Recommended — gemini-9-pro"`) || strings.Contains(w.Body.String(), `"gk"`) {
		t.Errorf("ai-models: %s", w.Body.String())
	}
	// A refresh that fails says so.
	if w := c.form("/settings/ai-models/refresh", url.Values{"provider": {"claude"}}); w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Set-Cookie"), "flash=") {
		t.Errorf("failed refresh: %d %v", w.Code, w.Header())
	}

	model, _ := config.Lookup("GEMINI_MODEL")
	if _, err := config.Validate(model, "not a model!"); err == nil {
		t.Error("free text should be refused")
	}
}
