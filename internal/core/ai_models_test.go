package core

import (
	"context"
	"strings"
	"testing"
)

func TestGeminiModelFiltering(t *testing.T) {
	for id, want := range map[string]bool{
		"gemini-3.8-flash": true, "gemini-3.1-pro-preview": true, "gemini-3-pro": true,
		"gemini-2.5-pro": false, "gemini-2.5-flash": false, // retired for new keys
		"gemini-2.5-pro-preview-05-06": false, "gemini-2.5-flash-preview-09-2025": false, "gemini-2.0-flash-001": false,
		"gemini-3-pro-image-preview": false, "gemini-3.1-flash-tts-preview": false, "gemini-3-flash-native-audio": false,
		"gemini-3.1-flash-live-preview": false, "gemini-embedding-001": false, "gemini-3-pro-aqa": false,
		"gemini-robotics-er-2-pro": false, "gemini-3-computer-use-pro": false, "gemini-3-pro-exp": false,
		"gemini-3.1-flash-lite": false, "gemini-pro-latest": false, "gemma-4-pro": false,
		"gemini-omni-1.1-flash": false, "gemini-omni-flash-preview": false, // video
	} {
		if got := usableGeminiModel(id); got != want {
			t.Errorf("%s: usable %v, want %v", id, got, want)
		}
	}
}

func TestListedModelAndRecommended(t *testing.T) {
	list := []AIModel{{ID: "a-1"}, {ID: "a-2"}}
	for v, want := range map[string]string{"": "", "auto": "", "a-2": "a-2", "typed-by-hand": ""} {
		if got := ListedModel(v, list); got != want {
			t.Errorf("%q: %q, want %q", v, got, want)
		}
	}
	if got := ListedModel("kept-without-a-list", nil); got != "kept-without-a-list" {
		t.Errorf("no list: %q", got)
	}
	if m, auto := pickModel("typed-by-hand", "also-gone", "fallback", list); m != "a-1" || !auto {
		t.Errorf("unlisted values should mean Recommended: %s %v", m, auto)
	}
	if got := RecommendedModel("gemini", nil); got != geminiModelFallback {
		t.Errorf("gemini fallback: %s", got)
	}
}

func TestModelListBelongsToItsKey(t *testing.T) {
	f := &aiFake{}
	eng, _ := recEngine(t, f)
	ctx := context.Background()
	if _, err := eng.refreshAIModels(ctx, "gemini"); err != nil || !eng.AIModelsReady(ctx, "gemini") {
		t.Fatalf("refresh: %v", err)
	}
	stored, _ := eng.st.GetKV(ctx, aiModelsKey+"gemini")
	if strings.Contains(stored, `"gk"`) || !strings.Contains(stored, AIKeyHash("gk")) {
		t.Fatalf("only a hash of the key is stored: %s", stored)
	}
	eng.cfg.GeminiKey = "another-key"
	if eng.AIModelsReady(ctx, "gemini") {
		t.Fatal("the old key's list shouldn't count for a new key")
	}
	if got := eng.freshAIModels(ctx, "gemini"); len(got) == 0 {
		t.Fatal("a new key should fetch its own list")
	}
	// A failed refresh keeps the list there is.
	eng.cfg.GeminiURL = "http://127.0.0.1:1"
	if err := eng.RefreshAIModelsNow(ctx, "gemini"); err == nil {
		t.Fatal("expected a problem")
	}
	if !eng.AIModelsReady(ctx, "gemini") {
		t.Fatal("the earlier list was lost")
	}
}

// A list saved before a filter change drops what's now filtered, without
// waiting for the next refresh.
func TestSavedGeminiListIsFiltered(t *testing.T) {
	e, _ := recEngine(t, &aiFake{})
	ctx := context.Background()
	e.saveAIModels(ctx, "gemini", aiModelCache{At: 1, Models: []AIModel{
		{ID: "gemini-3-pro"}, {ID: "gemini-omni-1.1-flash"}, {ID: "gemini-3.8-flash"}}})
	c, ok := e.cachedAIModels(ctx, "gemini")
	if !ok || len(c.Models) != 2 || c.Models[0].ID != "gemini-3-pro" || c.Models[1].ID != "gemini-3.8-flash" {
		t.Errorf("saved list: %v %v", ok, c.Models)
	}
}
