package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Plain words into filters, for Frontarr's search ("something funny with
// Tom Hanks from before I was born, 1985"). Frontarr reads the easy words
// itself with no AI; this is only asked for the rest. The services are asked
// in the usual order, and Claude only when the person said yes.

// WordFilters is what the words mean. Empty fields mean "not said".
type WordFilters struct {
	Kind       string   `json:"kind"` // "movie", "show" or ""
	YearFrom   int      `json:"year_from"`
	YearTo     int      `json:"year_to"`
	MinMinutes int      `json:"min_minutes"`
	MaxMinutes int      `json:"max_minutes"`
	Genres     []string `json:"genres"`
	People     []string `json:"people"`
	Countries  []string `json:"countries"`
	Languages  []string `json:"languages"`
	Watched    string   `json:"watched"` // "yes", "no" or ""
	Sort       string   `json:"sort"`    // "best", "newest", "oldest", "shortest", "longest" or ""
	UHD        bool     `json:"uhd"`
	Title      string   `json:"title"` // words that must be in the title
	Titles     []string `json:"titles"`
}

// ErrAskNeedsClaude: only Claude is left to ask, and nobody said yes to it.
var ErrAskNeedsClaude = errors.New("only Claude can read this now, and it needs your OK")

const wordsSystem = `You turn a person's request for something to watch into filters for their own film and TV library. Reply with one JSON object only, with these keys:
"kind": "movie", "show" or "" when either is fine.
"year_from", "year_to": first and last release year, or 0.
"min_minutes", "max_minutes": running time limits in minutes, or 0.
"genres": zero or more of Action, Adventure, Animation, Comedy, Crime, Documentary, Drama, Family, Fantasy, History, Horror, Music, Mystery, Romance, Science Fiction, Thriller, War, Western.
"people": full names of actors or directors that were asked for.
"countries": country names in English, as film databases write them (United States of America, United Kingdom, Japan).
"languages": spoken languages asked for, in English (French, Japanese).
"watched": "no" for unwatched, "yes" for already watched, else "".
"sort": "best", "newest", "oldest", "shortest", "longest" or "".
"uhd": true only when 4K was asked for.
"title": words that must be in the title, or "".
"titles": when the request can only be answered by naming titles (a mood, a theme, "like Alien", "heist films", award winners), up to 40 real titles that fit, best first; else an empty list.
Use only what the person asked for. Never add a filter they didn't ask for. No prose outside the JSON.`

// askPlainJSON asks one service for a JSON object, with its own instructions.
func (e *Engine) askPlainJSON(ctx context.Context, p, model, system, prompt string) (string, error) {
	switch p {
	case "gemini":
		var out struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
			PromptFeedback struct {
				BlockReason string `json:"blockReason"`
			} `json:"promptFeedback"`
		}
		err := postJSON(ctx, e.cfg.GeminiURL+"/v1beta/models/"+model+":generateContent",
			map[string]string{"x-goog-api-key": e.cfg.GeminiKey},
			map[string]any{
				"systemInstruction": map[string]any{"parts": []map[string]string{{"text": system}}},
				"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": prompt}}}},
				"generationConfig":  map[string]any{"responseMimeType": "application/json", "temperature": 0.2},
			}, &out)
		if err != nil {
			return "", err
		}
		if out.PromptFeedback.BlockReason != "" {
			return "", fmt.Errorf("blocked by Gemini: %s", out.PromptFeedback.BlockReason)
		}
		for _, c := range out.Candidates {
			var b strings.Builder
			for _, part := range c.Content.Parts {
				b.WriteString(part.Text)
			}
			if b.Len() > 0 {
				return b.String(), nil
			}
		}
		return "", errors.New("empty reply from Gemini")
	case "openai":
		var out struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		body := map[string]any{"model": model,
			"messages":        []map[string]string{{"role": "system", "content": system}, {"role": "user", "content": prompt}},
			"response_format": map[string]any{"type": "json_object"}}
		hdr := map[string]string{"Authorization": "Bearer " + e.cfg.OpenAIKey}
		err := postJSON(ctx, e.cfg.OpenAIURL+"/v1/chat/completions", hdr, body, &out)
		if err != nil && strings.HasPrefix(err.Error(), "400") {
			delete(body, "response_format")
			err = postJSON(ctx, e.cfg.OpenAIURL+"/v1/chat/completions", hdr, body, &out)
		}
		if err != nil {
			return "", err
		}
		if len(out.Choices) == 0 || out.Choices[0].Message.Content == "" {
			return "", errors.New("empty reply from OpenAI")
		}
		return out.Choices[0].Message.Content, nil
	case "claude":
		var out struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			StopReason string `json:"stop_reason"`
		}
		err := postJSON(ctx, e.cfg.AnthropicURL+"/v1/messages",
			map[string]string{"x-api-key": e.cfg.AnthropicKey, "anthropic-version": "2023-06-01"},
			map[string]any{"model": model, "max_tokens": 2000, "system": system,
				"messages": []map[string]any{{"role": "user", "content": prompt}}}, &out)
		if err != nil {
			return "", err
		}
		if out.StopReason == "refusal" {
			return "", errors.New("Claude refused this request")
		}
		var b strings.Builder
		for _, c := range out.Content {
			if c.Type == "text" {
				b.WriteString(c.Text)
			}
		}
		if b.Len() == 0 {
			return "", errors.New("empty reply from Claude")
		}
		return b.String(), nil
	}
	return "", fmt.Errorf("unknown provider %q", p)
}

// parseWordFilters reads a reply: the object, perhaps inside fences or text.
func parseWordFilters(text string) (f WordFilters, err error) {
	i, j := strings.Index(text, "{"), strings.LastIndex(text, "}")
	if i < 0 || j <= i {
		return f, errUnreadableReply
	}
	if json.Unmarshal([]byte(text[i:j+1]), &f) != nil {
		return f, errUnreadableReply
	}
	if f.Kind != "movie" && f.Kind != "show" {
		f.Kind = ""
	}
	if f.Watched != "yes" && f.Watched != "no" {
		f.Watched = ""
	}
	switch f.Sort {
	case "best", "newest", "oldest", "shortest", "longest":
	default:
		f.Sort = ""
	}
	year := func(y int) int {
		if y < 1880 || y > 2200 {
			return 0
		}
		return y
	}
	f.YearFrom, f.YearTo = year(f.YearFrom), year(f.YearTo)
	if f.MinMinutes < 0 || f.MinMinutes > 1000 {
		f.MinMinutes = 0
	}
	if f.MaxMinutes < 0 || f.MaxMinutes > 1000 {
		f.MaxMinutes = 0
	}
	clean := func(in []string, most int) []string {
		out := []string{}
		for _, s := range in {
			if s = strings.TrimSpace(s); s != "" && len(s) <= 120 && len(out) < most {
				out = append(out, s)
			}
		}
		return out
	}
	f.Genres, f.People, f.Countries, f.Languages, f.Titles = clean(f.Genres, 6), clean(f.People, 6), clean(f.Countries, 6), clean(f.Languages, 6), clean(f.Titles, 40)
	f.Title = strings.TrimSpace(f.Title)
	return f, nil
}

// WordsProviders says who would be asked: the services with a key in the
// usual order, Claude left out unless allowed. needsClaude: a yes to Claude
// would add one more to ask.
func (e *Engine) WordsProviders(allowClaude bool) (order []string, needsClaude bool) {
	for _, p := range e.AIProviders() {
		if p == "claude" && !allowClaude {
			needsClaude = true
			continue
		}
		order = append(order, p)
	}
	return order, needsClaude
}

// AskWords turns plain words into filters. It says which service answered.
// With nobody left to ask but Claude, and no yes, it answers ErrAskNeedsClaude
// without calling anything.
func (e *Engine) AskWords(ctx context.Context, q string, allowClaude bool) (WordFilters, string, error) {
	q = strings.TrimSpace(q)
	if q == "" || len(q) > 400 {
		return WordFilters{}, "", errors.New("say what you'd like in a sentence or less")
	}
	order, needsClaude := e.WordsProviders(allowClaude)
	if len(order) == 0 && !needsClaude {
		return WordFilters{}, "", errors.New("no AI service has a key yet. Add one in BackTrackarr's Settings")
	}
	var problems []string
	for _, p := range order {
		chain := e.modelChain(ctx, p, "")
		for i, model := range chain {
			text, err := e.askPlainJSON(ctx, p, model, wordsSystem, q)
			if err == nil {
				var f WordFilters
				if f, err = parseWordFilters(text); err == nil {
					return f, p, nil
				}
			}
			e.log.Warn("plain-words search: a service failed", "provider", p, "model", model, "err", friendlyAIError(p, err))
			if isKeyError(err) || i == len(chain)-1 {
				problems = append(problems, friendlyAIError(p, err))
				break
			}
		}
		if ctx.Err() != nil {
			return WordFilters{}, "", ctx.Err()
		}
	}
	if needsClaude {
		return WordFilters{}, "", ErrAskNeedsClaude
	}
	return WordFilters{}, "", errors.New(strings.Join(problems, " "))
}
