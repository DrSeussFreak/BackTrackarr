package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Which AI model is used: the recommended one (the newest each service offers
// this key), unless a specific model is chosen. The lists come from the
// services themselves, so a new model is picked up without an update.

// ModelAuto means "use the recommended model".
const ModelAuto = "auto"

// Used only until the first model list arrives, or if it can't be fetched.
const (
	claudeModelFallback = "claude-opus-5-5"
	geminiModelFallback = "gemini-3.1-pro-preview"
	openaiModelFallback = "gpt-5"
	aiModelsKey         = "ai_models|"
	aiModelChoiceKey    = "ai_model_choice|"
	aiModelsMaxAge      = 12 * time.Hour
	aiModelsCheckEvery  = time.Hour
)

// Gemini models Google still lists but refuses to run for new keys.
var retiredGemini = map[string]bool{"gemini-2.5-pro": true, "gemini-2.5-flash": true}

// A dated or numbered snapshot of a model, such as -05-06, -09-2025 or -001.
var geminiSnapshot = regexp.MustCompile(`-(\d{2}-\d{2}|\d{2}-\d{4}|\d{3})$`)

// AIModel is one model a key can use.
type AIModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type aiModelCache struct {
	At     int64     `json:"at"`
	Key    string    `json:"key"` // a hash of the API key the list is for
	Models []AIModel `json:"models"`
	Gone   []string  `json:"gone,omitempty"` // listed, but refused with "not found"
}

// AIKey is the API key in use for a service, or "".
func (e *Engine) AIKey(provider string) string {
	switch provider {
	case "claude":
		return e.cfg.AnthropicKey
	case "gemini":
		return e.cfg.GeminiKey
	case "openai":
		return e.cfg.OpenAIKey
	}
	return ""
}

// AIKeyHash identifies a key without storing it.
func AIKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:8])
}

func (c aiModelCache) fresh() bool { return time.Since(time.Unix(c.At, 0)) <= aiModelsMaxAge }

func (e *Engine) cachedAIModels(ctx context.Context, provider string) (aiModelCache, bool) {
	var c aiModelCache
	v, _ := e.st.GetKV(ctx, aiModelsKey+provider)
	// A list made with another key doesn't count.
	if v == "" || json.Unmarshal([]byte(v), &c) != nil || c.Key != AIKeyHash(e.AIKey(provider)) {
		return aiModelCache{}, false
	}
	if provider == "gemini" { // a saved list follows today's filter too
		c.Models = slices.DeleteFunc(c.Models, func(m AIModel) bool { return !usableGeminiModel(m.ID) })
	}
	if provider == "openai" {
		c.Models = slices.DeleteFunc(c.Models, func(m AIModel) bool { return !usableOpenAIModel(m.ID) })
	}
	return c, true
}

// AIModels lists a service's models, best choice first, from the saved list.
// A stale or missing list is refreshed in the background, so a page never
// waits on the service.
func (e *Engine) AIModels(ctx context.Context, provider string) []AIModel {
	c, ok := e.cachedAIModels(ctx, provider)
	if e.AIKey(provider) != "" && (!ok || !c.fresh()) {
		if e.aiRefreshing.CompareAndSwap(false, true) {
			go func() {
				defer e.aiRefreshing.Store(false)
				rctx, cancel := context.WithTimeout(e.ctx, 30*time.Second)
				defer cancel()
				e.refreshStaleAIModels(rctx)
			}()
		}
	}
	return c.Models
}

func (e *Engine) refreshStaleAIModels(ctx context.Context) {
	for _, p := range e.AIProviders() {
		if c, ok := e.cachedAIModels(ctx, p); !ok || !c.fresh() {
			_, _ = e.refreshAIModels(ctx, p) // a failure keeps the old list
		}
	}
}

// RunAIModels keeps the model lists no more than a day old, from startup on,
// whether or not anyone opens a page. A new key restarts the app, so its list
// is fetched right away.
func (e *Engine) RunAIModels(ctx context.Context) {
	t := time.NewTicker(aiModelsCheckEvery)
	defer t.Stop()
	for {
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		e.refreshStaleAIModels(rctx)
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RefreshAIModelsNow fetches a list because someone asked, and offers models
// that were set aside as unavailable again.
func (e *Engine) RefreshAIModelsNow(ctx context.Context, provider string) error {
	if e.AIKey(provider) == "" {
		return errors.New("add a key first")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	list, err := e.fetchAIModels(cctx, provider)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return errors.New("the service listed no usable models")
	}
	e.saveAIModels(ctx, provider, aiModelCache{At: time.Now().Unix(), Models: list})
	return nil
}

// AIModelsReady reports whether there is a list for the key in use.
func (e *Engine) AIModelsReady(ctx context.Context, provider string) bool {
	c, ok := e.cachedAIModels(ctx, provider)
	return ok && len(c.Models) > 0
}

// dropAIModel takes a model the service says doesn't exist out of the list.
// It stays out until the key changes or someone presses Refresh list.
func (e *Engine) dropAIModel(ctx context.Context, provider, model string) {
	c, ok := e.cachedAIModels(ctx, provider)
	if !ok {
		return
	}
	n := len(c.Models)
	c.Models = slices.DeleteFunc(c.Models, func(m AIModel) bool { return m.ID == model })
	if len(c.Models) < n {
		c.Gone = append(c.Gone, model)
		e.saveAIModels(ctx, provider, c)
	}
}

func (e *Engine) saveAIModels(ctx context.Context, provider string, c aiModelCache) {
	c.Key = AIKeyHash(e.AIKey(provider))
	b, _ := json.Marshal(c)
	_ = e.st.SetKV(ctx, aiModelsKey+provider, string(b))
}

// freshAIModels is AIModels for a request that is about to call the service
// anyway: it fetches the list when there isn't a recent one.
func (e *Engine) freshAIModels(ctx context.Context, provider string) []AIModel {
	c, ok := e.cachedAIModels(ctx, provider)
	if ok && c.fresh() && len(c.Models) > 0 {
		return c.Models
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if fresh, err := e.refreshAIModels(cctx, provider); err == nil {
		return fresh
	}
	return c.Models
}

func (e *Engine) fetchAIModels(ctx context.Context, provider string) ([]AIModel, error) {
	switch provider {
	case "claude":
		return e.fetchClaudeModels(ctx)
	case "gemini":
		return e.fetchGeminiModels(ctx)
	case "openai":
		return e.fetchOpenAIModels(ctx)
	}
	return nil, nil
}

func (e *Engine) refreshAIModels(ctx context.Context, provider string) ([]AIModel, error) {
	list, err := e.fetchAIModels(ctx, provider)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	old, _ := e.cachedAIModels(ctx, provider)
	list = slices.DeleteFunc(list, func(m AIModel) bool { return slices.Contains(old.Gone, m.ID) })
	e.saveAIModels(ctx, provider, aiModelCache{At: time.Now().Unix(), Models: list, Gone: old.Gone})
	return list, nil
}

func aiGetJSON(ctx context.Context, url string, hdr map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := aiHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return &aiStatusError{resp.Status}
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

type aiStatusError struct{ status string }

func (e *aiStatusError) Error() string { return "listing models: " + e.status }

// fetchClaudeModels returns Claude models newest first. Small "haiku" models
// go last, and restricted "mythos" models are left out, so the automatic
// choice is the newest full-size model.
func (e *Engine) fetchClaudeModels(ctx context.Context) ([]AIModel, error) {
	var res struct {
		Data []struct {
			ID        string `json:"id"`
			Name      string `json:"display_name"`
			CreatedAt string `json:"created_at"`
		} `json:"data"`
	}
	err := aiGetJSON(ctx, e.cfg.AnthropicURL+"/v1/models?limit=1000",
		map[string]string{"x-api-key": e.cfg.AnthropicKey, "anthropic-version": "2023-06-01"}, &res)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(res.Data, func(a, b int) bool { return res.Data[a].CreatedAt > res.Data[b].CreatedAt })
	var main, small []AIModel
	for _, m := range res.Data {
		id := strings.ToLower(m.ID)
		if m.ID == "" || strings.Contains(id, "mythos") {
			continue
		}
		name := m.Name
		if name == "" {
			name = m.ID
		}
		if strings.Contains(id, "haiku") {
			small = append(small, AIModel{m.ID, name})
		} else {
			main = append(main, AIModel{m.ID, name})
		}
	}
	return append(main, small...), nil
}

// usableGeminiModel reports whether a listed id belongs in a text picker.
func usableGeminiModel(id string) bool {
	if !strings.HasPrefix(id, "gemini-") || retiredGemini[id] || geminiSnapshot.MatchString(id) {
		return false
	}
	for _, w := range []string{"tts", "image", "vision", "embedding", "audio", "live", "aqa", "robotics",
		"computer", "gemma", "-exp", "lite", "customtools", "latest",
		"omni"} { // omni makes video
		if strings.Contains(id, w) {
			return false
		}
	}
	return true
}

// fetchGeminiModels returns Gemini text models: Pro models, then Flash models,
// which have their own (often larger) free allowance. In each group stable
// releases come first, newest first, then previews, so the first model is the
// newest stable Pro, or the newest Pro preview when there is no stable one.
func (e *Engine) fetchGeminiModels(ctx context.Context) ([]AIModel, error) {
	var res struct {
		Models []struct {
			Name    string   `json:"name"`
			Display string   `json:"displayName"`
			Methods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	err := aiGetJSON(ctx, e.cfg.GeminiURL+"/v1beta/models?pageSize=1000", map[string]string{"x-goog-api-key": e.cfg.GeminiKey}, &res)
	if err != nil {
		return nil, err
	}
	type scored struct {
		m     AIModel
		score float64
	}
	var pro, flash []scored
	for _, m := range res.Models {
		id := strings.TrimPrefix(m.Name, "models/")
		ok := false
		for _, x := range m.Methods {
			ok = ok || x == "generateContent"
		}
		if !ok || !usableGeminiModel(id) {
			continue
		}
		v, _ := strconv.ParseFloat(strings.SplitN(strings.TrimPrefix(id, "gemini-"), "-", 2)[0], 64)
		score := v // the newest version first
		if !strings.Contains(id, "preview") {
			score += 1000 // every stable release goes before any preview
		}
		name := m.Display
		if name == "" {
			name = id
		}
		switch {
		case strings.Contains(id, "-pro"):
			pro = append(pro, scored{AIModel{id, name}, score})
		case strings.Contains(id, "-flash"):
			flash = append(flash, scored{AIModel{id, name}, score})
		}
	}
	var out []AIModel
	for _, group := range [][]scored{pro, flash} {
		sort.SliceStable(group, func(a, b int) bool { return group[a].score > group[b].score })
		for _, s := range group {
			out = append(out, s.m)
		}
	}
	return out, nil
}

// AIModelChoice is the model picked on the Recommendations page ("" = the
// setting, which defaults to the newest).
func (e *Engine) AIModelChoice(ctx context.Context, provider string) string {
	v, _ := e.st.GetKV(ctx, aiModelChoiceKey+provider)
	return v
}

func (e *Engine) SetAIModelChoice(ctx context.Context, provider, model string) error {
	return e.st.SetKV(ctx, aiModelChoiceKey+provider, strings.TrimSpace(model))
}

func (e *Engine) configuredModel(provider string) (setting, fallback string) {
	switch provider {
	case "gemini":
		return e.cfg.GeminiModel, geminiModelFallback
	case "openai":
		return e.cfg.OpenAIModel, openaiModelFallback
	}
	return e.cfg.AnthropicModel, claudeModelFallback
}

// ListedModel returns v if it can be used: a specific model that is in the
// list, or any id while there's no list to check it against. Otherwise it
// returns "", which means the recommended model.
func ListedModel(v string, list []AIModel) string {
	v = strings.TrimSpace(v)
	if v == ModelAuto || len(list) > 0 && !slices.ContainsFunc(list, func(m AIModel) bool { return m.ID == v }) {
		return ""
	}
	return v
}

// RecommendedModel is what "Recommended" resolves to for a list.
func RecommendedModel(provider string, list []AIModel) string {
	if len(list) > 0 {
		return list[0].ID
	}
	return modelFallback(provider)
}

// modelFallback is used only until a service's model list arrives.
func modelFallback(provider string) string {
	switch provider {
	case "gemini":
		return geminiModelFallback
	case "openai":
		return openaiModelFallback
	}
	return claudeModelFallback
}

// pickModel returns the model to use and whether it was chosen automatically.
func pickModel(choice, setting, fallback string, list []AIModel) (string, bool) {
	for _, v := range []string{choice, setting} {
		if v = ListedModel(v, list); v != "" {
			return v, false
		}
	}
	if len(list) > 0 {
		return list[0].ID, true
	}
	return fallback, true
}

// AIModelInUse reports which model a service would use right now, from the
// saved list, and whether that was picked automatically as the newest.
func (e *Engine) AIModelInUse(ctx context.Context, provider string) (string, bool) {
	setting, fallback := e.configuredModel(provider)
	return pickModel(e.AIModelChoice(ctx, provider), setting, fallback, e.AIModels(ctx, provider))
}

// flashTries is how many of Gemini's Flash models are asked before giving up.
const flashTries = 3

// modelChain is the model to ask, followed by those to fall back to.
func (e *Engine) modelChain(ctx context.Context, provider, choice string) []string {
	list := e.freshAIModels(ctx, provider)
	setting, fallback := e.configuredModel(provider)
	first, _ := pickModel(choice, setting, fallback, list)
	chain := []string{first}
	for _, m := range list {
		if m.ID != first {
			chain = append(chain, m.ID)
			break
		}
	}
	// Gemini's free allowance is separate for each Flash model, and is often
	// the only one a free key has. The newest is also the one most often too
	// busy to answer, so the ones before it are asked too.
	if provider == "gemini" {
		n := 0
		for _, m := range list {
			if n == flashTries {
				break
			}
			if strings.Contains(m.ID, "-flash") {
				n++
				if !slices.Contains(chain, m.ID) {
					chain = append(chain, m.ID)
				}
			}
		}
	}
	return chain
}

// A dated OpenAI snapshot, such as gpt-5-2025-08-07.
var openaiSnapshot = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)

// usableOpenAIModel reports whether a listed id is a chat model for text.
func usableOpenAIModel(id string) bool {
	if !strings.HasPrefix(id, "gpt-") && !(len(id) > 1 && id[0] == 'o' && id[1] >= '1' && id[1] <= '9') {
		return false
	}
	if openaiSnapshot.MatchString(id) || strings.HasPrefix(id, "gpt-3") {
		return false
	}
	for _, w := range []string{"audio", "realtime", "tts", "transcribe", "image", "search", "embedding", "moderation",
		"instruct", "codex", "computer", "chat-latest", "-pro", "deep-research", "oss",
		"healthcare", "-live"} {
		if strings.Contains(id, w) {
			return false
		}
	}
	return true
}

// fetchOpenAIModels returns OpenAI's text models newest first, with the small
// "mini" and "nano" models last, so the automatic choice is the newest
// full-size one.
func (e *Engine) fetchOpenAIModels(ctx context.Context) ([]AIModel, error) {
	var res struct {
		Data []struct {
			ID      string `json:"id"`
			Created int64  `json:"created"`
		} `json:"data"`
	}
	if err := aiGetJSON(ctx, e.cfg.OpenAIURL+"/v1/models", map[string]string{"Authorization": "Bearer " + e.cfg.OpenAIKey}, &res); err != nil {
		return nil, err
	}
	sort.SliceStable(res.Data, func(a, b int) bool { return res.Data[a].Created > res.Data[b].Created })
	var main, small []AIModel
	for _, m := range res.Data {
		if !usableOpenAIModel(m.ID) {
			continue
		}
		if strings.Contains(m.ID, "mini") || strings.Contains(m.ID, "nano") {
			small = append(small, AIModel{m.ID, m.ID})
		} else {
			main = append(main, AIModel{m.ID, m.ID})
		}
	}
	return append(main, small...), nil
}
