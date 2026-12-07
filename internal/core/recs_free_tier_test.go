package core

import (
	"errors"
	"strings"
	"testing"
)

func TestGeminiFreeTierSaysTurnOnBilling(t *testing.T) {
	err := errors.New(`429 Too Many Requests: Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_requests, limit: 0`)
	if got := friendlyAIError("gemini", err); !strings.Contains(got, "billing") {
		t.Fatalf("got %q", got)
	}
	if got := friendlyAIError("claude", errors.New("429 Too Many Requests")); strings.Contains(got, "billing") {
		t.Fatalf("got %q", got)
	}
}
