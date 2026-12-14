package config

import "testing"

func TestChoiceLabel(t *testing.T) {
	if got := ChoiceLabel("AI_ORDER", "gemini,openai,claude"); got != "Gemini, then OpenAI, then Claude" {
		t.Fatalf("got %q", got)
	}
	if got := ChoiceLabel("LOG_LEVEL", "info"); got != "info" {
		t.Fatalf("got %q", got)
	}
}
