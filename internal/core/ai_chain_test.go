package core

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// The newest Flash model is often too busy, so older ones are asked as well,
// each once, and not every model there is.
func TestSeveralGeminiFlashModelsAreAsked(t *testing.T) {
	ctx := context.Background()
	eng, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{GeminiKey: "gk"})
	var c aiModelCache
	c.At = time.Now().Unix()
	for _, id := range []string{"gemini-3.1-pro-preview", "gemini-3.8-flash", "gemini-3.7-flash", "gemini-3.6-flash", "gemini-3.5-flash"} {
		c.Models = append(c.Models, AIModel{ID: id, Name: id})
	}
	eng.saveAIModels(ctx, "gemini", c)
	for choice, want := range map[string][]string{
		"":                 {"gemini-3.1-pro-preview", "gemini-3.8-flash", "gemini-3.7-flash", "gemini-3.6-flash"},
		"gemini-3.7-flash": {"gemini-3.7-flash", "gemini-3.1-pro-preview", "gemini-3.8-flash", "gemini-3.6-flash"},
	} {
		if got := eng.modelChain(ctx, "gemini", choice); !reflect.DeepEqual(got, want) {
			t.Errorf("chosen %q: asked %v, want %v", choice, got, want)
		}
	}
}

// One busy evening doesn't use up the day's retries.
func TestRecommendationRetriesSpreadOut(t *testing.T) {
	ctx := context.Background()
	eng, _, _ := testEngine(t, newFakePlex("srvA"), &config.Config{})
	now := time.Now().Truncate(time.Second)
	for i, wait := range []time.Duration{90 * time.Minute, 3 * time.Hour, 6 * time.Hour} {
		at := eng.recFailed(ctx, "alice", now)
		if got := at.Sub(now); got != wait {
			t.Fatalf("wait %d: %v, want %v", i+1, got, wait)
		}
		now = at
		eng.recRetryStarted(ctx, "alice", now)
	}
	if at := eng.recFailed(ctx, "alice", now); !at.IsZero() {
		t.Fatalf("a fourth retry in one day, at %v", at)
	}
}
