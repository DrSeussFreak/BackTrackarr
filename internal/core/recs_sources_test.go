package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestParseRecsAcceptsEveryShape(t *testing.T) {
	item := `{"kind":"movie","title":"Thief","year":1981,"reason":"x"}`
	for name, text := range map[string]string{
		"array":       `[` + item + `]`,
		"tool input":  `{"recommendations":[` + item + `]}`,
		"code fence":  "```json\n[" + item + "]\n```",
		"with prose":  "Here you go:\n[" + item + "]\nEnjoy!",
		"fenced tool": "```\n{\"recommendations\":[" + item + "]}\n```",
	} {
		got, err := parseRecs(text)
		if err != nil || len(got) != 1 || got[0].Title != "Thief" {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	if _, err := parseRecs("I'd suggest Thief and Heat."); err != errUnreadableReply {
		t.Fatalf("prose only: %v", err)
	}
}

// aiFake stands in for Claude and Gemini.
type aiFake struct {
	mu           sync.Mutex
	claudeBodies []string
	claudeModels []string
	geminiBodies []string
	geminiModels []string
	claudeReply  func(n int) any
	claudeStatus func(model, body string) (int, string) // non-zero status fails that call
	deadGemini   string                                 // this model answers 404, like a retired one
	followUps    bool                                   // let "asking for more" requests through; otherwise they get an empty list
	quotaGemini  string                                 // models containing this answer 429, like a free-tier limit
	geminiReply  func(n int, body string) (int, string) // overrides Gemini's answer: status and reply text
}

func (f *aiFake) server(t *testing.T) *httptest.Server {
	t.Helper()
	recs := []map[string]any{
		{"kind": "movie", "title": "Thief", "year": 1981, "reason": "a"},
		{"kind": "movie", "title": "Ronin", "year": 1998, "reason": "b"},
		{"kind": "show", "title": "Crime Story", "year": 1986, "reason": "c"},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		switch {
		case r.URL.Path == "/v1/messages" && !f.followUps && strings.Contains(string(b), "You already suggested these"):
			json.NewEncoder(w).Encode(map[string]any{"stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "[]"}}})
		case strings.Contains(r.URL.Path, ":generateContent") && !f.followUps && f.geminiReply == nil && strings.Contains(string(b), "You already suggested these"):
			json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": "[]"}}}}}})
		case r.URL.Path == "/v1/messages":
			f.claudeBodies = append(f.claudeBodies, string(b))
			var sent struct {
				Model string `json:"model"`
			}
			json.Unmarshal(b, &sent)
			f.claudeModels = append(f.claudeModels, sent.Model)
			if f.claudeStatus != nil {
				if code, msg := f.claudeStatus(sent.Model, string(b)); code != 0 {
					w.WriteHeader(code)
					io.WriteString(w, msg)
					return
				}
			}
			if f.claudeReply != nil {
				json.NewEncoder(w).Encode(f.claudeReply(len(f.claudeBodies)))
				return
			}
			txt, _ := json.Marshal(map[string]any{"recommendations": recs})
			json.NewEncoder(w).Encode(map[string]any{"stop_reason": "end_turn", "content": []any{
				map[string]any{"type": "thinking", "thinking": ""}, map[string]any{"type": "text", "text": string(txt)}}})
		case r.URL.Path == "/v1/models":
			if r.Header.Get("x-api-key") == "" {
				http.Error(w, "auth", 401)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{
				{"id": "claude-old-4", "display_name": "Claude Old 4", "created_at": "2025-01-01T00:00:00Z"},
				{"id": "claude-haiku-9", "display_name": "Claude Haiku 9", "created_at": "2026-12-01T00:00:00Z"},
				{"id": "claude-mythos-9", "display_name": "Claude Mythos 9", "created_at": "2026-11-20T00:00:00Z"},
				{"id": "claude-new-9", "display_name": "Claude New 9", "created_at": "2026-11-01T00:00:00Z"},
				{"id": "claude-mid-8", "display_name": "Claude Mid 8", "created_at": "2026-06-01T00:00:00Z"},
			}})
		case r.URL.Path == "/v1beta/models":
			json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{
				{"name": "models/gemini-9.0-pro-preview", "supportedGenerationMethods": []string{"generateContent"}},
				{"name": "models/gemini-8.5-pro", "supportedGenerationMethods": []string{"generateContent"}},
				{"name": "models/gemini-9.5-pro-image", "supportedGenerationMethods": []string{"generateContent"}},
				{"name": "models/gemini-9.8-pro-preview-customtools", "supportedGenerationMethods": []string{"generateContent"}},
				{"name": "models/gemini-pro-latest", "supportedGenerationMethods": []string{"generateContent"}},
				{"name": "models/gemini-9.9-flash", "supportedGenerationMethods": []string{"generateContent"}},
				{"name": "models/gemini-9.9-pro-embed", "supportedGenerationMethods": []string{"embedContent"}},
			}})
		case strings.Contains(r.URL.Path, ":generateContent"):
			m := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1beta/models/"), ":generateContent")
			f.geminiModels = append(f.geminiModels, m)
			f.geminiBodies = append(f.geminiBodies, string(b))
			if f.quotaGemini != "" && strings.Contains(m, f.quotaGemini) {
				w.WriteHeader(http.StatusTooManyRequests)
				io.WriteString(w, `{"error":{"code":429,"message":"You exceeded your current quota","status":"RESOURCE_EXHAUSTED"}}`)
				return
			}
			if m == f.deadGemini {
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"error":{"code":404,"message":"This model is no longer available","status":"NOT_FOUND"}}`)
				return
			}
			txt, _ := json.Marshal(recs)
			if f.geminiReply != nil {
				code, text := f.geminiReply(len(f.geminiBodies), string(b))
				if code != 0 {
					w.WriteHeader(code)
					io.WriteString(w, text)
					return
				}
				txt = []byte(text)
			}
			json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": string(txt)}}}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func recEngine(t *testing.T, f *aiFake, arr ...config.ArrInstance) (*Engine, *store.Store) {
	t.Helper()
	srv := f.server(t)
	cfg := &config.Config{AnthropicKey: "ck", AnthropicModel: "claude-test", AnthropicURL: srv.URL,
		GeminiKey: "gk", GeminiModel: "gemini-old", GeminiURL: srv.URL, Arr: arr, WatchedPercent: 80}
	eng, st, _ := testEngine(t, newFakePlex("srvA"), cfg)
	return eng, st
}

func TestClaudeIsAskedForStructuredOutput(t *testing.T) {
	f := &aiFake{}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.claudeBodies[0], `"output_config"`) || !strings.Contains(f.claudeBodies[0], `"json_schema"`) ||
		strings.Contains(f.claudeBodies[0], "tool_choice") {
		t.Fatal("Claude should be asked for structured output, never a forced tool")
	}
	runs, _ := st.RecRuns(ctx, 5)
	if len(runs) != 1 || runs[0].Error != "" || len(runs[0].Recs) != 3 {
		t.Fatalf("runs: %+v", runs)
	}
}

func TestUnreadableReplyIsRetriedOnce(t *testing.T) {
	f := &aiFake{}
	f.claudeReply = func(n int) any {
		text := "I'd suggest a few films you'd enjoy."
		if n > 1 {
			text = `[{"kind":"movie","title":"Thief","year":1981,"reason":"a"}]`
		}
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
	}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	if len(f.claudeBodies) != 2 || !strings.Contains(f.claudeBodies[1], "only the JSON") {
		t.Fatalf("expected one retry, got %d calls", len(f.claudeBodies))
	}
	runs, _ := st.RecRuns(ctx, 5)
	if runs[0].Error != "" || len(runs[0].Recs) != 1 {
		t.Fatalf("run: %+v", runs[0])
	}
}

func TestOneProviderFailingKeepsTheOther(t *testing.T) {
	f := &aiFake{}
	f.claudeReply = func(int) any {
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": "No list today."}}}
	}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	var said []string
	err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, func(s string) { said = append(said, s) })
	if err != nil {
		t.Fatalf("one failure must not fail the run: %v", err)
	}
	runs, _ := st.RecRuns(ctx, 5)
	byProvider := map[string]*store.RecRun{}
	for _, r := range runs {
		byProvider[r.Provider] = r
	}
	c, g := byProvider["claude"], byProvider["gemini"]
	if c == nil || c.Error != "Claude's reply couldn't be read, even after asking again." || !strings.Contains(c.ErrorDetail, "No list today.") {
		t.Fatalf("claude run: %+v", c)
	}
	if strings.ContainsAny(c.Error, "{}") {
		t.Fatalf("the visible error should be one plain sentence: %q", c.Error)
	}
	if g == nil || g.Error != "" || len(g.Recs) != 3 {
		t.Fatalf("gemini run: %+v", g)
	}
	if all := strings.Join(said, "|"); !strings.HasSuffix(all, "Gemini (gemini-8.5-pro): 3 new recommendations") || strings.Contains(all, "couldn't") {
		t.Fatalf("a failure passes quietly to the next service: %q", all)
	}
}

func TestFailedModelFallsBackToTheNextOne(t *testing.T) {
	f := &aiFake{deadGemini: "gemini-8.5-pro"}
	eng, st := recEngine(t, f)
	eng.cfg.GeminiModel = ModelAuto
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "gemini", Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	// The next Pro model is next; image, lite and embedding models never qualify.
	if got := strings.Join(f.geminiModels, ","); got != "gemini-8.5-pro,gemini-9.0-pro-preview" {
		t.Fatalf("models tried: %s", got)
	}
	runs, _ := st.RecRuns(ctx, 5)
	if len(runs) != 1 || runs[0].Error != "" || runs[0].Model != "gemini-9.0-pro-preview" || len(runs[0].Recs) != 3 {
		t.Fatalf("run: %+v", runs[0])
	}
	if len(f.claudeBodies) != 0 {
		t.Fatal("the other service shouldn't be used when a second model worked")
	}
	// The model that wasn't found is no longer offered, even after a daily refresh,
	// until someone presses Refresh list.
	ids := func() (out []string) {
		for _, m := range eng.AIModels(ctx, "gemini") {
			out = append(out, m.ID)
		}
		return out
	}
	if got := strings.Join(ids(), ","); got != "gemini-9.0-pro-preview,gemini-9.9-flash" {
		t.Fatalf("after a 404: %s", got)
	}
	if _, err := eng.refreshAIModels(ctx, "gemini"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids(), ","); got != "gemini-9.0-pro-preview,gemini-9.9-flash" {
		t.Fatalf("after a refresh: %s", got)
	}
	if err := eng.RefreshAIModelsNow(ctx, "gemini"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids(), ","); got != "gemini-8.5-pro,gemini-9.0-pro-preview,gemini-9.9-flash" {
		t.Fatalf("after Refresh list: %s", got)
	}
}

func TestAsksAgainWhenMostSuggestionsAreOwned(t *testing.T) {
	f := &aiFake{followUps: true}
	f.claudeReply = func(n int) any {
		list := `[{"kind":"movie","title":"Thief","year":1981,"reason":"a"},{"kind":"movie","title":"Ronin","year":1998,"reason":"b"}]`
		if n == 2 {
			list = `[{"kind":"movie","title":"Thief","year":1981,"reason":"a"},{"kind":"movie","title":"Manhunter","year":1986,"reason":"c"},{"kind":"movie","title":"Le Samourai","year":1967,"reason":"d"}]`
		}
		if n > 2 {
			list = `[]`
		}
		return map[string]any{"stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": list}}}
	}
	eng, st := recEngine(t, f, config.ArrInstance{Kind: "radarr", Name: "radarr"})
	ctx := context.Background()
	if _, err := st.DB.Exec(`INSERT INTO arr_items(instance,arr_id,kind,title,year,hash,seen_at) VALUES('radarr',1,'movie','Ronin',1998,'h',1)`); err != nil {
		t.Fatal(err)
	}
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 4}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.RecRuns(ctx, 1)
	var got []string
	for _, c := range runs[0].Recs {
		got = append(got, c.Title)
	}
	if strings.Join(got, ",") != "Thief,Manhunter,Le Samourai" {
		t.Fatalf("kept: %v", got)
	}
	if len(f.claudeBodies) != 3 || !strings.Contains(f.claudeBodies[1], "You already suggested these") || !strings.Contains(f.claudeBodies[1], "- Ronin") {
		t.Fatalf("expected two follow-up requests naming earlier titles, got %d calls", len(f.claudeBodies))
	}
}

func TestGeminiQuotaFallsBackToFlash(t *testing.T) {
	f := &aiFake{quotaGemini: "-pro"}
	eng, st := recEngine(t, f)
	eng.cfg.GeminiModel = ModelAuto
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "gemini", Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.geminiModels, ","); got != "gemini-8.5-pro,gemini-9.0-pro-preview,gemini-9.9-flash" {
		t.Fatalf("models tried: %s", got)
	}
	runs, _ := st.RecRuns(ctx, 5)
	if len(runs) != 1 || runs[0].Error != "" || runs[0].Model != "gemini-9.9-flash" || len(runs[0].Recs) != 3 {
		t.Fatalf("run: %+v", runs[0])
	}
}

func TestNewestModelIsTheDefault(t *testing.T) {
	f := &aiFake{}
	eng, st := recEngine(t, f)
	eng.cfg.AnthropicModel, eng.cfg.GeminiModel = ModelAuto, ModelAuto
	ctx := context.Background()
	for _, p := range []string{"claude", "gemini"} {
		if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: p, AllowClaude: true, Count: 5}, noReport); err != nil {
			t.Fatal(err)
		}
	}
	// Newest full-size Claude: not the small haiku, not restricted mythos.
	if got := strings.Join(f.claudeModels, ","); got != "claude-new-9" {
		t.Fatalf("claude used %s", got)
	}
	if got := strings.Join(f.geminiModels, ","); got != "gemini-8.5-pro" {
		t.Fatalf("gemini used %s", got)
	}
	if m, auto := eng.AIModelInUse(ctx, "claude"); m != "claude-new-9" || !auto {
		t.Fatalf("in use: %s %v", m, auto)
	}
	var ids []string
	for _, m := range eng.AIModels(ctx, "claude") {
		ids = append(ids, m.ID)
	}
	if got := strings.Join(ids, ","); got != "claude-new-9,claude-mid-8,claude-old-4,claude-haiku-9" {
		t.Fatalf("claude list: %s", got)
	}
	ids = nil
	for _, m := range eng.AIModels(ctx, "gemini") {
		ids = append(ids, m.ID)
	}
	if got := strings.Join(ids, ","); got != "gemini-8.5-pro,gemini-9.0-pro-preview,gemini-9.9-flash" {
		t.Fatalf("gemini list: %s", got)
	}

	// A model picked on the page wins over automatic.
	f.claudeModels = nil
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5, ClaudeModel: "claude-mid-8"}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.RecRuns(ctx, 1)
	if strings.Join(f.claudeModels, ",") != "claude-mid-8" || runs[0].Model != "claude-mid-8" {
		t.Fatalf("picked model not used: %v", f.claudeModels)
	}
}

func TestServiceFallsBackToTheOtherOne(t *testing.T) {
	f := &aiFake{}
	f.claudeStatus = func(string, string) (int, string) { return 529, `{"error":{"type":"overloaded_error"}}` }
	eng, st := recEngine(t, f)
	eng.cfg.AnthropicModel = ModelAuto
	ctx := context.Background()
	var said []string
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, func(s string) { said = append(said, s) }); err != nil {
		t.Fatalf("the other service should have covered it: %v", err)
	}
	// Two Claude models were tried before moving to Gemini.
	if got := strings.Join(f.claudeModels, ","); got != "claude-new-9,claude-mid-8" {
		t.Fatalf("claude models tried: %s", got)
	}
	runs, _ := st.RecRuns(ctx, 5)
	if len(runs) != 2 || runs[0].Provider != "gemini" || len(runs[0].Recs) != 3 || runs[1].Error != "Claude is busy right now. Try again in a few minutes." {
		t.Fatalf("runs: %+v %+v", runs[0], runs[1])
	}
	if last := said[len(said)-1]; !strings.Contains(last, "Gemini (") {
		t.Fatalf("job message: %q", last)
	}
}

func TestBadKeyDoesNotTryOtherModels(t *testing.T) {
	f := &aiFake{}
	f.claudeStatus = func(string, string) (int, string) { return 401, `{"error":{"message":"invalid x-api-key"}}` }
	eng, st := recEngine(t, f)
	eng.cfg.AnthropicModel, eng.cfg.GeminiKey = ModelAuto, ""
	if err := eng.Recommend(context.Background(), RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, noReport); err != nil {
		t.Fatalf("err: %v", err)
	}
	if runs, _ := st.RecRuns(context.Background(), 1); runs[0].Error != "Claude rejected the API key. Check it in Settings." {
		t.Fatalf("why it failed is kept in the log: %+v", runs[0])
	}
	if len(f.claudeModels) != 1 {
		t.Fatalf("a rejected key shouldn't be retried on another model: %v", f.claudeModels)
	}
}

func TestOlderClaudeModelWithoutStructuredOutput(t *testing.T) {
	f := &aiFake{}
	f.claudeStatus = func(_, body string) (int, string) {
		if strings.Contains(body, "output_config") {
			return 400, `{"error":{"message":"output_config: structured outputs are not supported for this model"}}`
		}
		return 0, ""
	}
	eng, st := recEngine(t, f)
	eng.cfg.AnthropicModel = "claude-old-4"
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.RecRuns(ctx, 1)
	if len(f.claudeBodies) != 2 || strings.Contains(f.claudeBodies[1], "output_config") || len(runs[0].Recs) != 3 || runs[0].Model != "claude-old-4" {
		t.Fatalf("plain retry failed: %d calls, run %+v", len(f.claudeBodies), runs[0])
	}
}

func TestIgnoredTitlesNeverComeBack(t *testing.T) {
	f := &aiFake{}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	if err := st.IgnoreRec(ctx, "me", "movie", "Thief", 1981); err != nil {
		t.Fatal(err)
	}
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.RecRuns(ctx, 5)
	for _, c := range runs[0].Recs {
		if c.Title == "Thief" {
			t.Fatal("an ignored title was recommended")
		}
	}
	if len(runs[0].Recs) != 2 || !strings.Contains(f.claudeBodies[0], "not interested in these") {
		t.Fatalf("recs %+v", runs[0].Recs)
	}
	// Someone else's ignore list doesn't apply.
	if err := eng.Recommend(ctx, RecRequest{User: "other", Provider: "claude", AllowClaude: true, Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ = st.RecRuns(ctx, 5)
	if len(runs[0].Recs) != 3 {
		t.Fatalf("other person: %+v", runs[0].Recs)
	}
	if n, _ := st.VisibleRecCount(ctx, "me"); n != 2 {
		t.Fatalf("visible for me: %d", n)
	}
	if err := st.UnignoreRec(ctx, "me", "movie", store.NormTitle("Thief")); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.VisibleRecCount(ctx, "me"); n != 2 { // that run already left it out
		t.Fatalf("after restore: %d", n)
	}
}

func TestAdultFollowsTheChosenSources(t *testing.T) {
	f := &aiFake{}
	eng, st := recEngine(t, f,
		config.ArrInstance{Kind: "radarr", Name: "radarr"},
		config.ArrInstance{Kind: "radarr", Name: "radarr2", Adult: true})
	ctx := context.Background()
	for i, it := range []struct{ inst, title string }{{"radarr", "Paddington"}, {"radarr2", "Private Feature"}, {"radarr", "Ronin"}} {
		if _, err := st.DB.Exec(`INSERT INTO arr_items(instance,arr_id,kind,title,year,hash,seen_at) VALUES(?,?,'movie',?,2000,'h',1)`, it.inst, i+1, it.title); err != nil {
			t.Fatal(err)
		}
	}
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	st.RecordPlay(ctx, m.ID, "me", time.Now(), "trakt-pull", "", false)

	// By default the adult instance is off, and so is anything adult.
	var adultOff, adultOn bool
	for _, s := range eng.RecSources(ctx, "me") {
		switch s.ID {
		case "arr:radarr":
			adultOff = s.Checked && !s.Adult
		case "arr:radarr2":
			adultOn = s.Checked || !s.Adult
		}
	}
	if !adultOff || adultOn {
		t.Fatal("radarr should start checked and radarr2 (adult) unchecked")
	}
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	p := f.claudeBodies[0]
	if strings.Contains(p, "Private Feature") || !strings.Contains(p, "Do not recommend pornographic or adult titles") || !strings.Contains(p, "Paddington") {
		t.Fatalf("default prompt leaked or dropped a source:\n%s", p)
	}
	runs, _ := st.RecRuns(ctx, 5)
	for _, c := range runs[0].Recs {
		if c.Title == "Ronin" {
			t.Fatal("a title already in a chosen collection was recommended")
		}
	}

	// Choosing only the adult instance makes results follow it.
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5, Sources: []string{"arr:radarr2"}}, noReport); err != nil {
		t.Fatal(err)
	}
	p = f.claudeBodies[1]
	if !strings.Contains(p, "Private Feature") || strings.Contains(p, "Paddington") || strings.Contains(p, "Heat (1995)") ||
		!strings.Contains(p, "chose adult sources (radarr2)") || strings.Contains(p, "Do not recommend pornographic") {
		t.Fatalf("adult-source prompt wrong:\n%s", p)
	}

	// A saved choice is used when a request doesn't name sources.
	if err := eng.SaveRecSources(ctx, "me", []string{"plays:trakt"}); err != nil {
		t.Fatal(err)
	}
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	p = f.claudeBodies[2]
	if !strings.Contains(p, "Heat (1995)") || strings.Contains(p, "Paddington") || strings.Contains(p, "Private Feature") {
		t.Fatalf("saved-source prompt wrong:\n%s", p)
	}
}

func TestRefreshUsesLastChoicesWithoutTheNoteOrClaude(t *testing.T) {
	f := &aiFake{}
	eng, _ := recEngine(t, f)
	ctx := context.Background()
	if eng.RefreshRecs("me") {
		t.Fatal("nobody asked yet, so nothing should refresh")
	}
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Kind: "movie", Count: 7, Note: "one-off mood"}, noReport); err != nil {
		t.Fatal(err)
	}
	req, ok := eng.lastRecRequest(ctx, "me")
	if !ok || req.Kind != "movie" || req.Count != 7 || req.Provider != "auto" || req.Note != "" || req.AllowClaude {
		t.Fatalf("saved request: %+v %v", req, ok)
	}
	if !eng.RefreshRecs("me") {
		t.Fatal("refresh should start")
	}
	for end := time.Now().Add(10 * time.Second); eng.Jobs.AnyRunning(); {
		if time.Now().After(end) {
			t.Fatal("refresh never finished")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.claudeBodies) != 1 || len(f.geminiModels) != 1 {
		t.Fatalf("an automatic refresh must use Gemini and never Claude: claude=%d gemini=%d", len(f.claudeBodies), len(f.geminiModels))
	}
}

func TestClaudeIsNeverUsedWithoutAnOK(t *testing.T) {
	f := &aiFake{quotaGemini: "gemini"}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	// Claude first without the OK: Claude is passed over, the next is asked,
	// and a failure there ends quietly.
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", Count: 5}, noReport); err != nil {
		t.Fatalf("claude first without OK: %v", err)
	}
	// With only Claude set up, nothing is sent without the OK.
	gk := eng.cfg.GeminiKey
	eng.cfg.GeminiKey = ""
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "auto", Count: 5}, noReport); !errors.Is(err, ErrClaudeNeedsOK) {
		t.Fatalf("only Claude, without OK: %v", err)
	}
	eng.cfg.GeminiKey = gk
	// Gemini first; when it fails, Claude is not a silent fallback.
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "auto", Count: 5}, noReport); err != nil {
		t.Fatalf("a failing service ends quietly: %v", err)
	}
	// "Both" without the OK is Gemini only.
	_ = eng.Recommend(ctx, RecRequest{User: "me", Provider: "both", Count: 5}, noReport)
	if len(f.claudeBodies) != 0 {
		t.Fatalf("Claude was called %d times without an OK", len(f.claudeBodies))
	}
	// With the OK, Claude covers for Gemini.
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "auto", Count: 5, AllowClaude: true}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.RecRuns(ctx, 1)
	if len(f.claudeBodies) != 1 || runs[0].Provider != "claude" || len(runs[0].Recs) != 3 {
		t.Fatalf("fallback with OK: %d claude calls, run %+v", len(f.claudeBodies), runs[0])
	}
}

func TestGeminiGoesFirstByDefault(t *testing.T) {
	f := &aiFake{}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Count: 5, AllowClaude: true}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.RecRuns(ctx, 5)
	if len(runs) != 1 || runs[0].Provider != "gemini" || len(f.claudeBodies) != 0 {
		t.Fatalf("default should ask Gemini only: %d runs, %d claude calls", len(runs), len(f.claudeBodies))
	}
}

func TestEveryFailedModelIsKept(t *testing.T) {
	f := &aiFake{quotaGemini: "-pro"}
	eng, st := recEngine(t, f)
	eng.cfg.GeminiModel = ModelAuto
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "gemini", Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.RecRuns(ctx, 1)
	d := runs[0].ErrorDetail
	if runs[0].Error != "" || !strings.Contains(d, "gemini-9.0-pro-preview: 429") || !strings.Contains(d, "gemini-8.5-pro: 429") {
		t.Fatalf("detail should name each failed model: %q", d)
	}
}

func TestAlreadyWatchedRecommendation(t *testing.T) {
	f := &aiFake{}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "gemini", Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.RecRuns(ctx, 1)
	var movie, show int64
	for _, c := range runs[0].Recs {
		if c.Title == "Thief" {
			movie = c.ID
		}
		if c.Title == "Crime Story" {
			show = c.ID
		}
	}
	title, recorded, err := eng.RecWatched(ctx, movie)
	if err != nil || !recorded || title != "Thief" {
		t.Fatalf("movie: %q %v %v", title, recorded, err)
	}
	if _, recorded, err = eng.RecWatched(ctx, show); err != nil || !recorded {
		t.Fatalf("a show's episodes are recorded in the background: %v %v", recorded, err)
	}
	if s, _ := st.Stats(ctx, "me"); s.Movies != 1 || s.Episodes != 0 {
		t.Fatalf("plays: %+v", s)
	}
	rows, _ := st.History(ctx, store.HistoryQuery{User: "me", Limit: 5})
	if len(rows) != 1 || rows[0].Source != "manual" || time.Unix(rows[0].WatchedAt, 0).Year() != 1981 {
		t.Fatalf("the play should be recorded when the movie came out (1981): %+v", rows)
	}
	aside, _ := st.IgnoredRecs(ctx, "me")
	if len(aside) != 2 || !aside[0].Watched || !aside[1].Watched {
		t.Fatalf("set aside: %+v", aside)
	}
	// Neither comes back, and the service is told they were watched.
	f.geminiBodies = nil
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "gemini", Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ = st.RecRuns(ctx, 1)
	if len(runs[0].Recs) != 0 { // Ronin is already on the list; the other two were watched
		t.Fatalf("after marking watched: %+v", runs[0].Recs)
	}
	if list, _ := eng.RecList(ctx, "me"); len(list) != 1 || list[0].Title != "Ronin" {
		t.Fatalf("the list should hold only what's left to watch: %+v", list)
	}
	if !strings.Contains(f.geminiBodies[0], "Also already watched (elsewhere)") || !strings.Contains(f.geminiBodies[0], "Crime Story") {
		t.Fatal("the prompt should list titles marked as already watched")
	}
}

// numbered answers each call with the next `per` made-up movies.
func numbered(per int) func(int, string) (int, string) {
	return func(n int, _ string) (int, string) {
		var list []map[string]any
		for i := 0; i < per; i++ {
			list = append(list, map[string]any{"kind": "movie", "title": fmt.Sprintf("Film %04d", (n-1)*per+i), "year": 1990, "reason": "r",
				"because": []string{"Heat (1995)", "Unknown Film"}})
		}
		b, _ := json.Marshal(list)
		return 0, string(b)
	}
}

func TestHundredsAreBuiltOverManyRequests(t *testing.T) {
	f := &aiFake{geminiReply: numbered(30)}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	m.IDs.IMDB = "tt0113277"
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	var said []string
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "gemini", Count: 100}, func(s string) { said = append(said, s) }); err != nil {
		t.Fatal(err)
	}
	list, _ := eng.RecList(ctx, "me")
	if len(list) != 100 {
		t.Fatalf("list has %d titles, want 100", len(list))
	}
	if len(f.geminiBodies) != 4 { // 30 a call
		t.Fatalf("calls: %d", len(f.geminiBodies))
	}
	if !strings.Contains(f.geminiBodies[0], "Recommend 40 titles") || !strings.Contains(f.geminiBodies[3], "Recommend 30 titles") ||
		!strings.Contains(f.geminiBodies[3], "- Film 0089") {
		t.Fatal("each call should ask for a batch and name what was already offered")
	}
	if runs, _ := st.RecentRecRuns(ctx, "me", 5); len(runs) != 1 || runs[0].Count != 100 || runs[0].Error != "" {
		t.Fatalf("one request is one entry: %+v", runs[0])
	}
	// The titles that led to a pick link to IMDb when the viewer has played them.
	why := list[0].Because
	if len(why) != 2 || why[0].Title != "Heat" || why[0].IMDB != "tt0113277" || why[1].Title != "Unknown Film" || why[1].IMDB != "" {
		t.Fatalf("because: %+v", why)
	}
	// Asking again adds to the same list, tells the service what's on it, and never repeats.
	f.geminiBodies = nil
	f.geminiReply = func(n int, body string) (int, string) {
		if n == 1 {
			return numbered(30)(1, body) // the same 30 again
		}
		return numbered(30)(n+10, body)
	}
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "gemini", Count: 10}, noReport); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.geminiBodies[0], "Already on the viewer's recommendation list") || !strings.Contains(f.geminiBodies[0], "- Film 0042") {
		t.Fatal("the service should be told what's already listed")
	}
	list, _ = eng.RecList(ctx, "me")
	seen := map[string]bool{}
	for _, c := range list {
		if seen[c.Title] {
			t.Fatalf("%s is on the list twice", c.Title)
		}
		seen[c.Title] = true
	}
	if len(list) != 110 {
		t.Fatalf("list has %d titles, want 110", len(list))
	}
	if n := RecRequestsFor(300); n != 15 {
		t.Fatalf("estimate for 300: %d", n)
	}
}

func TestLongListKeepsWhatItHasWhenTheServiceStops(t *testing.T) {
	f := &aiFake{}
	f.geminiReply = func(n int, body string) (int, string) {
		if n > 2 {
			return 429, `{"error":{"code":429,"message":"You exceeded your current quota"}}`
		}
		return numbered(30)(n, body)
	}
	old := recRatePause
	recRatePause = time.Millisecond
	t.Cleanup(func() { recRatePause = old })
	eng, st := recEngine(t, f)
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "gemini", Count: 200}, noReport); err != nil {
		t.Fatalf("a stop partway is not a failure: %v", err)
	}
	if list, _ := eng.RecList(ctx, "me"); len(list) != 60 {
		t.Fatalf("kept %d, want 60", len(list))
	}
	if len(f.geminiBodies) != 4 { // two good, one refused, one retry after waiting
		t.Fatalf("calls: %d", len(f.geminiBodies))
	}
	runs, _ := st.RecentRecRuns(ctx, "me", 1)
	if runs[0].Error != "" || !strings.Contains(runs[0].ErrorDetail, "Stopped at 60 of 200") {
		t.Fatalf("run: %+v", runs[0])
	}
	if len(f.claudeBodies) != 0 {
		t.Fatal("Claude must not step in")
	}
}

func TestRecommendationsCarryPlotAndRatings(t *testing.T) {
	meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/3/search/movie":
			json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"id": 11, "title": r.URL.Query().Get("query"), "release_date": "1981-03-27"}}})
		case r.URL.Path == "/3/search/tv":
			json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{}})
		case r.URL.Path == "/3/movie/11/external_ids":
			json.NewEncoder(w).Encode(map[string]any{"imdb_id": "tt0083190"})
		case r.URL.Path == "/3/movie/11":
			json.NewEncoder(w).Encode(map[string]any{"imdb_id": "tt0083190", "overview": "A safecracker wants out.", "vote_average": 7.2, "vote_count": 1234})
		case r.URL.Path == "/3/movie/11/watch/providers":
			json.NewEncoder(w).Encode(map[string]any{"results": map[string]any{}})
		case r.URL.Path == "/" && r.URL.Query().Get("apikey") == "ok" && r.URL.Query().Get("i") == "tt0083190":
			json.NewEncoder(w).Encode(map[string]any{"Response": "True", "imdbRating": "7.4", "imdbVotes": "112,345",
				"Ratings": []map[string]string{{"Source": "Rotten Tomatoes", "Value": "80%"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(meta.Close)
	f := &aiFake{}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	// A recommendation made before plots and ratings existed is filled in later.
	legacy := &store.RecRun{User: "me", Provider: "gemini", Model: "g", Prompt: "p", Recs: []store.Rec{{Kind: "movie", Title: "Thief", Year: 1981}}}
	if err := st.SaveRecRun(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	eng.cfg.TMDBKey, eng.cfg.TMDBURL, eng.cfg.OMDBKey, eng.cfg.OMDBURL, eng.cfg.StreamingRegion = "k", meta.URL, "ok", meta.URL, "US"
	if n := eng.FillMissingRecDetails(ctx); n != 1 {
		t.Fatalf("filled %d", n)
	}
	list, _ := eng.RecList(ctx, "me")
	c := list[0]
	if c.Overview != "A safecracker wants out." || c.TMDBRating != 7.2 || c.TMDBVotes != 1234 || c.IMDBRating != 7.4 || c.IMDBVotes != 112345 ||
		c.RT != "80%" || c.IMDB != "tt0083190" || c.Rating() != 7.4 || !c.Detailed {
		t.Fatalf("details: %+v", c)
	}
	if n := eng.FillMissingRecDetails(ctx); n != 0 {
		t.Fatalf("a filled title shouldn't be looked up again: %d", n)
	}
	// New ones get them as they're made; a title TMDB doesn't know is left plain.
	if err := eng.Recommend(ctx, RecRequest{User: "other", Provider: "gemini", Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	list, _ = eng.RecList(ctx, "other")
	got := map[string]store.Rec{}
	for _, c := range list {
		got[c.Title] = c
	}
	if got["Ronin"].IMDBRating != 7.4 || got["Ronin"].Overview == "" || got["Crime Story"].Overview != "" || !got["Crime Story"].Detailed {
		t.Fatalf("new recs: %+v", list)
	}
}

func TestInstanceChooser(t *testing.T) {
	f := &aiFake{}
	eng, _ := recEngine(t, f,
		config.ArrInstance{Kind: "radarr", Name: "radarr"}, config.ArrInstance{Kind: "radarr", Name: "radarr-4k"},
		config.ArrInstance{Kind: "sonarr", Name: "sonarr"}, config.ArrInstance{Kind: "whisparr", Name: "whisparr"})
	ctx := context.Background()
	if got := strings.Join(eng.ArrFor(ctx, "movie"), ","); got != "radarr,radarr-4k,whisparr" {
		t.Fatalf("movie instances: %s", got)
	}
	if got := strings.Join(eng.ArrFor(ctx, "show"), ","); got != "sonarr,whisparr" {
		t.Fatalf("show instances: %s", got)
	}
	if err := eng.SetArrDefault(ctx, "movie", "sonarr"); err == nil {
		t.Fatal("Sonarr can't be the default for movies")
	}
	if err := eng.SetArrDefault(ctx, "movie", "radarr-4k"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(eng.ArrFor(ctx, "movie"), ","); got != "radarr-4k,radarr,whisparr" || eng.ArrDefault(ctx, "movie") != "radarr-4k" {
		t.Fatalf("the default should come first: %s", got)
	}
	if eng.ArrDefault(ctx, "show") != "sonarr" {
		t.Fatal("shows default to the first Sonarr")
	}
}

// Titles marked "already watched" before they were added to history are
// recorded once, on their release dates, and never twice.
func TestBackfillRecordsWatchedAsideOnce(t *testing.T) {
	f := &aiFake{}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	if err := st.MarkRecWatched(ctx, "me", "movie", "Thief", 1981); err != nil {
		t.Fatal(err)
	}
	if n := eng.BackfillRecWatched(ctx); n != 1 {
		t.Fatalf("backfilled %d, want 1", n)
	}
	if n := eng.BackfillRecWatched(ctx); n != 0 {
		t.Fatalf("second backfill: %d", n)
	}
	rows, _ := st.History(ctx, store.HistoryQuery{User: "me", Limit: 5})
	if len(rows) != 1 || time.Unix(rows[0].WatchedAt, 0).Year() != 1981 {
		t.Fatalf("history: %+v", rows)
	}
}

// A TMDB id the service remembered that belongs to another title is dropped,
// and the title is found by name instead.
func TestWrongTMDBIdIsReplaced(t *testing.T) {
	meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/3/tv/99":
			json.NewEncoder(w).Encode(map[string]any{"name": "Adventures of Sonic the Hedgehog", "first_air_date": "1993-09-06", "overview": "Sonic and Tails."})
		case "/3/search/tv":
			json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{{"id": 22, "name": "Californication", "first_air_date": "2007-08-13"}}})
		case "/3/tv/22", "/3/tv/22/external_ids":
			json.NewEncoder(w).Encode(map[string]any{"name": "Californication", "first_air_date": "2007-08-13", "overview": "A troubled novelist.", "external_ids": map[string]any{"imdb_id": "tt0904208"}})
		case "/3/tv/22/watch/providers", "/3/tv/99/watch/providers":
			json.NewEncoder(w).Encode(map[string]any{"results": map[string]any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(meta.Close)
	eng, _ := recEngine(t, &aiFake{})
	eng.cfg.TMDBKey, eng.cfg.TMDBURL = "k", meta.URL
	rec := store.Rec{Kind: "show", Title: "Californication", Year: 2007, TMDB: 99, IMDB: "tt0000001"}
	eng.fillRecDetails(context.Background(), &rec)
	if rec.TMDB != 22 || rec.Overview != "A troubled novelist." || rec.IMDB != "tt0904208" {
		t.Fatalf("rec: %+v", rec)
	}
	right := store.Rec{Kind: "show", Title: "Californication", Year: 2007, TMDB: 22}
	eng.fillRecDetails(context.Background(), &right)
	if right.TMDB != 22 || right.Overview != "A troubled novelist." {
		t.Fatalf("a matching id should be kept: %+v", right)
	}
}

// Plays "Already watched" added at the moment it was pressed move to the
// release date, once; nothing else is touched.
func TestFixRecWatchedDates(t *testing.T) {
	eng, st := recEngine(t, &aiFake{})
	ctx := context.Background()
	_ = st.SetKV(ctx, recWatchedBackfillKey, "1") // as on a server that had the old behaviour
	if err := st.MarkRecWatched(ctx, "me", "movie", "Thief", 1981); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkRecWatched(ctx, "me", "show", "Bluey", 0); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(-time.Hour)
	add := func(m model.Media, user, source string, at time.Time) int64 {
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordPlay(ctx, m.ID, user, at, source, "", false); err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	thief := add(model.Media{Kind: model.Movie, Title: "Thief", Year: 1981}, "me", "manual", now)
	add(model.Media{Kind: model.Movie, Title: "Thief", Year: 1981}, "me", "plex-webhook", now.Add(-time.Minute)) // a real viewing stays
	add(model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}, "me", "manual", now)                          // not set aside: stays
	add(model.Media{Kind: model.Movie, Title: "Thief", Year: 1981}, "you", "manual", now)                        // someone else's: stays
	bluey := add(model.Media{Kind: model.Episode, Title: "Magic Xylophone", ShowTitle: "Bluey", Season: 1, Episode: 1, Year: 2018}, "me", "manual", now)
	add(model.Media{Kind: model.Movie, Title: "Thief", Year: 1981}, "me", "manual", now.Add(-30*24*time.Hour)) // a month before the press: stays
	// Added by the job a press started, days later: moved too.
	late := add(model.Media{Kind: model.Episode, Title: "Hospital", ShowTitle: "Bluey", Season: 1, Episode: 2, Year: 2018}, "me", "manual", now.Add(72*time.Hour-2*time.Hour))

	// Bluey's episodes have no air date anywhere, so they go to their year
	// rather than staying on the day they were marked.
	if n := eng.FixRecWatchedDates(ctx); n != 3 {
		t.Fatalf("moved %d, want 3", n)
	}
	if n := eng.FixRecWatchedDates(ctx); n != 0 {
		t.Fatalf("second run moved %d", n)
	}
	rows, _ := st.History(ctx, store.HistoryQuery{Limit: 50})
	years := map[string]int{}
	for _, r := range rows {
		y := time.Unix(r.WatchedAt, 0).Year()
		k := r.User + "|" + r.Source + "|" + r.Media.Title
		if r.Media.ID == thief && r.User == "me" && r.Source == "manual" && y == 1981 {
			years["moved"]++
			continue
		}
		if (r.Media.ID == bluey || r.Media.ID == late) && y == 2018 {
			years["bluey"]++
			continue
		}
		if y == 1981 {
			t.Errorf("%s shouldn't have moved", k)
		}
	}
	if years["bluey"] != 2 {
		t.Fatalf("Bluey's episodes should be on 2018: %+v", rows)
	}
	if years["moved"] != 1 {
		t.Fatalf("Thief's hand-added play should be on 1981: %+v", rows)
	}
}

// The Trakt watchlist and lists move, once, to everyone's ignored
// recommendations; anything added here stays on the watchlist.
func TestMoveTraktWatchlistToIgnored(t *testing.T) {
	eng, st := recEngine(t, &aiFake{})
	ctx := context.Background()
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	st.RecordPlay(ctx, m.ID, "sam", time.Now().Add(-time.Hour), "test", "", false)
	list, err := st.CreateWatchList(ctx, "Trakt favourites", "trakt")
	if err != nil {
		t.Fatal(err)
	}
	add := func(it store.WatchItem) {
		if _, _, err := st.AddWatchItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	add(store.WatchItem{Kind: "movie", Title: "Thief", Year: 1981, Source: "trakt"})
	add(store.WatchItem{Kind: "show", Title: "Red Dwarf", Year: 1988, Source: "trakt", ListID: list})
	add(store.WatchItem{Kind: "movie", Title: "Ronin", Year: 1998, Source: "web"})
	wl, err := st.CreateWatchList(ctx, "Imported list", "wetrakr")
	if err != nil {
		t.Fatal(err)
	}
	add(store.WatchItem{Kind: "movie", Title: "Collateral", Year: 2004, Source: "wetrakr", ListID: wl})

	if n := eng.MoveTraktWatchlistToIgnored(ctx); n != 3 {
		t.Fatalf("moved %d, want 3", n)
	}
	if n := eng.MoveTraktWatchlistToIgnored(ctx); n != 0 {
		t.Fatalf("second run moved %d", n)
	}
	left, _ := st.WatchItems(ctx, 0, "")
	if len(left) != 1 || left[0].Title != "Ronin" {
		t.Fatalf("watchlist left: %+v", left)
	}
	if _, ok := st.WatchListByID(ctx, wl); ok {
		t.Fatal("the WeTrakr list is still there")
	}
	if _, ok := st.WatchListByID(ctx, list); ok {
		t.Error("the emptied Trakt list should be gone")
	}
	ign, _ := st.IgnoredSet(ctx, "sam")
	if len(ign) != 3 || !ign["movie|collateral"] {
		t.Fatalf("sam's ignored: %v", ign)
	}
}

func TestAIOrder(t *testing.T) {
	for in, want := range map[string]string{"": "gemini,openai,claude", "openai,claude,gemini": "openai,claude,gemini",
		"Claude, nonsense": "claude,gemini,openai", "gemini,gemini": "gemini,openai,claude"} {
		if got := strings.Join(config.AIOrder(in), ","); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
	e := &Engine{cfg: &config.Config{AIOrder: config.AIOrder("claude,openai,gemini"), GeminiKey: "g", OpenAIKey: "o", AnthropicKey: "c"}}
	for _, c := range []struct {
		req  RecRequest
		want string
	}{
		{RecRequest{Provider: "auto"}, "openai,gemini"}, // Claude left out without the OK
		{RecRequest{Provider: "auto", AllowClaude: true}, "claude,openai,gemini"},
		{RecRequest{Provider: "gemini", AllowClaude: true}, "gemini,claude,openai"},
		{RecRequest{Provider: "both"}, "openai,gemini"},
	} {
		got, err := e.recProviders(c.req)
		if err != nil || strings.Join(got, ",") != c.want {
			t.Errorf("%+v: %v %v, want %s", c.req, got, err, c.want)
		}
	}
	for id, ok := range map[string]bool{"gpt-5": true, "gpt-5-mini": true, "o3": true, "gpt-4o-audio-preview": false, "gpt-5-2025-08-07": false,
		"text-embedding-3-large": false, "dall-e-3": false, "gpt-image-1": false, "omni-moderation-latest": false, "gpt-3.5-turbo": false,
		"gpt-6.3-astra": true, "gpt-6.2-sol": true, "gpt-6.3-astra-healthcare": false, "gpt-live-1.1": false} {
		if usableOpenAIModel(id) != ok {
			t.Errorf("%s: want %v", id, ok)
		}
	}
}

func TestOpenAIIsAskedInOrder(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ok" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "gpt-9", "created": 9}, {"id": "gpt-9-mini", "created": 10}, {"id": "tts-1", "created": 11}}})
		case "/v1/chat/completions":
			var in map[string]any
			json.NewDecoder(r.Body).Decode(&in)
			asked = append(asked, in["model"].(string))
			recs := `{"recommendations":[{"kind":"movie","title":"Thief","year":1981,"imdb_id":"","tmdb_id":0,"tvdb_id":0,"reason":"r","because":[]}]}`
			json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": recs}, "finish_reason": "stop"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	f := &aiFake{quotaGemini: "gemini"}
	eng, st := recEngine(t, f)
	eng.cfg.OpenAIKey, eng.cfg.OpenAIURL, eng.cfg.OpenAIModel = "ok", srv.URL, ModelAuto
	ctx := context.Background()
	var said []string
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "auto", Count: 1}, func(s string) { said = append(said, s) }); err != nil {
		t.Fatal("Gemini failing should move on to OpenAI:", err)
	}
	if len(f.claudeBodies) != 0 || strings.Join(asked, ",") == "" || asked[0] != "gpt-9" {
		t.Fatalf("claude calls %d, openai asked %v", len(f.claudeBodies), asked)
	}
	runs, _ := st.RecRuns(ctx, 2)
	if runs[0].Provider != "openai" || runs[1].Provider != "gemini" || runs[1].Error == "" {
		t.Fatalf("runs: %+v / %+v", runs[0], runs[1])
	}
	if all := strings.Join(said, "|"); !strings.Contains(all, "asking OpenAI…") || strings.Contains(all, "didn't") {
		t.Fatal(said)
	}
}

func TestPartwayStopIsFilledByTheNext(t *testing.T) {
	f := &aiFake{followUps: true}
	// Claude's first answer works; asking it for more fails.
	f.claudeStatus = func(_, body string) (int, string) {
		if strings.Contains(body, "You already suggested these") {
			return 529, `{"error":{"type":"overloaded_error"}}`
		}
		return 0, ""
	}
	eng, st := recEngine(t, f)
	ctx := context.Background()
	if err := eng.Recommend(ctx, RecRequest{User: "me", Provider: "claude", AllowClaude: true, Count: 5}, noReport); err != nil {
		t.Fatal(err)
	}
	runs, _ := st.RecRuns(ctx, 5)
	if len(runs) != 2 || runs[1].Provider != "claude" || runs[0].Provider != "gemini" || len(f.geminiBodies) == 0 {
		t.Fatalf("Gemini should fill in what Claude didn't: %d runs, %d gemini calls", len(runs), len(f.geminiBodies))
	}
}
