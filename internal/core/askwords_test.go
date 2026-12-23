package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Plain words are read by Gemini first, then OpenAI, and by Claude only after
// a yes. Fake services only: no real AI request is made.
func TestAskWordsOrder(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	works := map[string]bool{"gemini": true, "openai": true, "claude": true}
	reply := "```json\n{\"kind\":\"movie\",\"genres\":[\"Comedy\"],\"people\":[\"Tom Hanks\"],\"year_to\":1989,\"sort\":\"silly\",\"titles\":[]}\n```"
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		p := ""
		switch {
		case r.URL.Path == "/v1/messages":
			p = "claude"
		case strings.Contains(r.URL.Path, ":generateContent"):
			p = "gemini"
		case r.URL.Path == "/v1/chat/completions":
			p = "openai"
		default:
			http.NotFound(w, r)
			return
		}
		asked = append(asked, p)
		if !works[p] {
			http.Error(w, `{"error":{"message":"Rate limit reached"}}`, 429)
			return
		}
		switch p {
		case "claude":
			json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "text", "text": reply}}})
		case "gemini":
			json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": reply}}}}}})
		case "openai":
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
		}
	}))
	defer ai.Close()
	cfg := &config.Config{AnthropicKey: "ck", AnthropicModel: "claude-test", AnthropicURL: ai.URL,
		GeminiKey: "gk", GeminiModel: "gemini-test", GeminiURL: ai.URL,
		OpenAIKey: "ok", OpenAIModel: "gpt-test", OpenAIURL: ai.URL}
	eng, _, _ := testEngine(t, newFakePlex("srvA"), cfg)
	ctx := context.Background()
	first := func() string {
		mu.Lock()
		defer mu.Unlock()
		out := strings.Join(dedupe(asked), ",")
		asked = nil
		return out
	}

	f, by, err := eng.AskWords(ctx, "funny Tom Hanks films from the 80s", false)
	if err != nil || by != "gemini" || f.Kind != "movie" || f.YearTo != 1989 || f.Sort != "" || len(f.People) != 1 {
		t.Fatalf("gemini first: %+v %q %v", f, by, err)
	}
	if got := first(); got != "gemini" {
		t.Fatalf("asked %s", got)
	}

	works["gemini"] = false
	if _, by, err = eng.AskWords(ctx, "funny films", false); err != nil || by != "openai" {
		t.Fatalf("openai second: %q %v", by, err)
	}
	if got := first(); got != "gemini,openai" {
		t.Fatalf("asked %s", got)
	}

	// Both down and no yes: Claude is not called, and the answer says why.
	works["openai"] = false
	if _, _, err = eng.AskWords(ctx, "funny films", false); !errors.Is(err, ErrAskNeedsClaude) {
		t.Fatalf("without a yes: %v", err)
	}
	if got := first(); strings.Contains(got, "claude") {
		t.Fatalf("Claude was asked without a yes: %s", got)
	}
	if _, by, err = eng.AskWords(ctx, "funny films", true); err != nil || by != "claude" {
		t.Fatalf("with a yes: %q %v", by, err)
	}
	if got := first(); got != "gemini,openai,claude" {
		t.Fatalf("asked %s", got)
	}

	// A yes doesn't move Claude forward: Gemini still answers when it can.
	works["gemini"] = true
	if _, by, _ = eng.AskWords(ctx, "funny films", true); by != "gemini" {
		t.Fatalf("Claude allowed, but Gemini works: %q", by)
	}
}

func dedupe(in []string) (out []string) {
	for _, s := range in {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}
