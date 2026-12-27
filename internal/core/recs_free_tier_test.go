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

// Out of credit and asked too often need different things from the person.
func TestNoCreditIsNotARateLimit(t *testing.T) {
	for _, c := range []struct{ service, err, want string }{
		{"openai", `429 Too Many Requests: {"error":{"code":"insufficient_quota","message":"You exceeded your current quota, please check your plan and billing details."}}`, "out of credit"},
		{"claude", "400 Bad Request: Your credit balance is too low to access the API", "out of credit"},
		{"openai", "429 Too Many Requests: Rate limit reached for requests", "how often"},
		{"gemini", "429: You exceeded your current quota, please check your plan and billing details.", "how often"},
	} {
		if got := friendlyAIError(c.service, errors.New(c.err)); !strings.Contains(got, c.want) {
			t.Errorf("%s, %q: got %q", c.service, c.err, got)
		}
	}
}
