package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// A failed automatic run is tried again after recRetryAfter, at most three
// times a day, Gemini then OpenAI and never Claude; a run that works clears it.
// Fake services only: no real AI request is made.
func TestRecRetrySooner(t *testing.T) {
	var mu sync.Mutex
	asked := map[string]int{}
	geminiWorks := false
	ai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		reply := `[{"kind":"movie","title":"Thief","year":1981,"reason":"Mann"}]`
		switch {
		case r.URL.Path == "/v1/messages":
			asked["claude"]++
			json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "text", "text": reply}}})
		case strings.Contains(r.URL.Path, ":generateContent"):
			asked["gemini"]++
			if !geminiWorks {
				http.Error(w, `{"error":{"message":"Your prepayment credits are depleted"}}`, 402)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": reply}}}}}})
		case r.URL.Path == "/v1/chat/completions":
			asked["openai"]++
			http.Error(w, `{"error":{"message":"Rate limit reached"}}`, 429)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ai.Close()
	old, oldPause := recRetryAfter, recRatePause
	recRetryAfter, recRatePause = 90*time.Minute, 0
	t.Cleanup(func() { recRetryAfter, recRatePause = old, oldPause })

	cfg := &config.Config{AnthropicKey: "ck", AnthropicModel: "claude-test", AnthropicURL: ai.URL,
		GeminiKey: "gk", GeminiModel: "gemini-test", GeminiURL: ai.URL,
		OpenAIKey: "ok", OpenAIModel: "gpt-test", OpenAIURL: ai.URL, RecRefresh: 24 * time.Hour}
	eng, _, _ := testEngine(t, newFakePlex("srvA"), cfg)
	ctx := context.Background()
	// Asked once by hand with Claude allowed: that OK isn't kept.
	eng.saveLastRecRequest(ctx, RecRequest{User: "alice", Provider: "claude", AllowClaude: true, Count: 5})

	if !eng.RefreshRecs("alice") {
		t.Fatal("the automatic run didn't start")
	}
	eng.Jobs.Wait(30 * time.Second)
	first := eng.RecRetryAt(ctx, "alice")
	if first == 0 || time.Until(time.Unix(first, 0)) < 80*time.Minute || time.Until(time.Unix(first, 0)) > 100*time.Minute {
		t.Fatalf("not tried again in about 90 minutes: %v", time.Until(time.Unix(first, 0)))
	}
	mu.Lock()
	if asked["claude"] != 0 || asked["gemini"] == 0 || asked["openai"] == 0 {
		t.Fatalf("asked %v: want Gemini, then OpenAI, never Claude", asked)
	}
	mu.Unlock()

	// Not yet due: nothing starts.
	eng.recRefreshTick(ctx, []string{"alice"}, cfg.RecRefresh, time.Unix(first, 0).Add(-time.Minute))
	eng.Jobs.Wait(30 * time.Second)
	if eng.RecRetryAt(ctx, "alice") != first {
		t.Fatal("a retry ran early")
	}
	// Three retries, each failing; after the third it waits for the usual refresh.
	now := time.Unix(first, 0)
	for i := 1; i <= 3; i++ {
		eng.recRefreshTick(ctx, []string{"alice"}, cfg.RecRefresh, now.Add(time.Second))
		eng.Jobs.Wait(30 * time.Second)
		st := eng.recRetryState(ctx, "alice")
		if len(st.Tries) != i {
			t.Fatalf("retry %d not counted: %+v", i, st)
		}
		if i < 3 && st.Next == 0 {
			t.Fatalf("retry %d: no next retry", i)
		}
		if i == 3 && st.Next != 0 {
			t.Fatalf("a fourth retry in one day: %+v", st)
		}
		if st.Next != 0 {
			now = time.Unix(st.Next, 0)
		}
	}
	mu.Lock()
	if asked["claude"] != 0 {
		t.Fatal("Claude was asked by an automatic run")
	}
	geminiWorks = true
	mu.Unlock()
	// The next run that works clears it.
	if !eng.RefreshRecs("alice") {
		t.Fatal("didn't start")
	}
	eng.Jobs.Wait(30 * time.Second)
	if st := eng.recRetryState(ctx, "alice"); st.Next != 0 || len(st.Tries) != 0 {
		t.Fatalf("not cleared after a run that worked: %+v", st)
	}
}
