package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// AI recommendations: BackTrackarr sends a taste profile built from your ratings,
// rewatches and recent plays to Claude and/or Gemini (with your own API
// keys) and keeps every run. Results you've already watched, already have or
// chose to ignore are dropped; titles already in Plex are flagged.

type RecRequest struct {
	User         string
	Provider     string // auto (the saved order) | gemini | openai | claude: that one first, then the rest in order
	Kind         string // any | movie | show
	Count        int
	IncludeAdult bool
	Note         string   // optional: "something light", "80s sci-fi"...
	OnlyMine     bool     // keep only titles in Plex or on MY_STREAMING_SERVICES
	Sources      []string // RecSource ids; nil means the saved or default choice
	ClaudeModel  string   // "" = the setting, which defaults to the newest model
	GeminiModel  string
	OpenAIModel  string
	// AllowClaude: the person agreed, for this request, to use Claude. Without
	// it Claude is never called, whether chosen or as a fallback.
	AllowClaude bool
}

// ErrClaudeNeedsOK means the request could only continue by using Claude.
var ErrClaudeNeedsOK = errors.New("this needs your OK to use Claude. Tick \"Allow Claude\" and press Recommend")

// AIProviders lists the services that have a key, in the order they're asked.
func (e *Engine) AIProviders() []string {
	var out []string
	for _, p := range config.AIOrder(strings.Join(e.cfg.AIOrder, ",")) {
		if e.AIKey(p) != "" {
			out = append(out, p)
		}
	}
	return out
}

// AIName is how a service is called on screen.
func AIName(p string) string {
	if n := map[string]string{"claude": "Claude", "gemini": "Gemini", "openai": "OpenAI"}[p]; n != "" {
		return n
	}
	return p
}

// CanRecommendAutomatically: a service other than Claude has a key, since
// automatic runs never use Claude.
func (e *Engine) CanRecommendAutomatically() bool {
	for _, p := range e.AIProviders() {
		if p != "claude" {
			return true
		}
	}
	return false
}

var aiHTTP = &http.Client{Timeout: 3 * time.Minute}

const recSystem = `You are a film and TV recommendation engine. You receive a viewer's taste profile and reply with JSON only: an array of objects with keys "kind" ("movie" or "show"), "title", "year" (first release year, integer), "imdb_id" (if you know it, else ""), "tmdb_id" (integer or 0), "tvdb_id" (integer or 0, shows only), "because" (an array of one to three titles copied exactly from the viewer's profile that led you to this pick), and "reason" (one specific sentence saying what this title shares with those: tone, subject, maker or cast; no generic praise). Recommend only real, released titles the viewer has not already watched. No prose outside the JSON.`

func fmtRated(rs []store.Rated, withRating bool) string {
	var b strings.Builder
	for _, r := range rs {
		b.WriteString("- ")
		b.WriteString(r.Title)
		if r.Year > 0 {
			fmt.Fprintf(&b, " (%d)", r.Year)
		}
		fmt.Fprintf(&b, " [%s]", r.Kind)
		if withRating && r.Rating > 0 {
			fmt.Fprintf(&b, " rated %.1f/10", r.Rating)
		}
		if !withRating && r.Plays > 1 {
			fmt.Fprintf(&b, " ×%d", r.Plays)
		}
		b.WriteString("\n")
	}
	return b.String()
}

func (e *Engine) buildPrompt(ctx context.Context, req RecRequest, sel recSelection) (string, error) {
	var b strings.Builder
	b.WriteString("Recommend " + recCountMark + " titles")
	switch req.Kind {
	case "movie":
		b.WriteString(" (movies only)")
	case "show":
		b.WriteString(" (TV shows only)")
	default:
		b.WriteString(" (a mix of movies and TV shows)")
	}
	b.WriteString(".\n")
	switch {
	case len(sel.adultNames) > 0:
		fmt.Fprintf(&b, "The viewer chose adult sources (%s). Recommend titles in the same style as what's in those sources; adult titles are allowed.\n",
			strings.Join(sel.adultNames, ", "))
	case req.IncludeAdult:
		b.WriteString("Adult titles are allowed if they fit the profile.\n")
	default:
		b.WriteString("Do not recommend pornographic or adult titles.\n")
	}
	if n := strings.TrimSpace(req.Note); n != "" {
		fmt.Fprintf(&b, "The viewer's request for this batch: %s\n", n)
	}

	var loved, low []store.Rated
	if sel.ratings {
		top, err := e.st.RatedTitles(ctx, req.User, true, 40)
		if err != nil {
			return "", err
		}
		loved = append(loved, top...)
		bottom, err := e.st.RatedTitles(ctx, req.User, false, 15)
		if err != nil {
			return "", err
		}
		for _, r := range bottom {
			if r.Rating > 0 && r.Rating <= 5 {
				low = append(low, r)
			}
		}
	}
	if sel.plexRatings {
		top, err := e.st.ArchiveRated(ctx, true, 40)
		if err != nil {
			return "", err
		}
		loved = append(loved, top...)
	}
	if len(loved) > 0 {
		b.WriteString("\nHighest rated by the viewer:\n" + fmtRated(loved, true))
	}
	if len(low) > 0 {
		b.WriteString("\nRated low (avoid things like these):\n" + fmtRated(low, true))
	}
	if sel.families != "none" {
		most, err := e.st.MostPlayedFrom(ctx, req.User, sel.private, sel.families, 30)
		if err != nil {
			return "", err
		}
		recent, err := e.st.RecentTitlesFrom(ctx, req.User, sel.private, sel.families, 30)
		if err != nil {
			return "", err
		}
		if len(most) > 0 {
			b.WriteString("\nMost played and rewatched:\n" + fmtRated(most, false))
		}
		if len(recent) > 0 {
			b.WriteString("\nWatched recently:\n" + fmtRated(recent, false))
		}
	}
	for _, in := range sel.arr {
		lib, err := e.st.ArrLibrary(ctx, in.Name, 40)
		if err != nil {
			return "", err
		}
		if len(lib) > 0 {
			label := in.Name
			if in.Adult {
				label += ", adult"
			}
			fmt.Fprintf(&b, "\nIn the viewer's %s collection (%s), already owned:\n%s", in.Kind, label, fmtRated(lib, false))
		}
	}
	if aside, err := e.st.IgnoredRecs(ctx, req.User); err == nil && len(aside) > 0 {
		var watched, unwanted []string
		for _, r := range aside {
			line := fmt.Sprintf("- %s [%s]\n", r.Title, r.Kind)
			if r.Watched && len(watched) < 100 {
				watched = append(watched, line)
			} else if !r.Watched && len(unwanted) < 60 {
				unwanted = append(unwanted, line)
			}
		}
		if len(watched) > 0 {
			b.WriteString("\nAlso already watched (elsewhere):\n" + strings.Join(watched, ""))
		}
		if len(unwanted) > 0 {
			b.WriteString("\nThe viewer said they're not interested in these; don't suggest them or anything too similar:\n" + strings.Join(unwanted, ""))
		}
	}
	b.WriteString("\nEverything listed above has already been watched or is owned; don't recommend it.\n")
	return b.String(), nil
}

type aiRec struct {
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Year   any    `json:"year"`
	IMDB   string `json:"imdb_id"`
	TMDB   any    `json:"tmdb_id"`
	TVDB   any    `json:"tvdb_id"`
	Reason string `json:"reason"`
	// Because: the viewer's own titles that led to the pick.
	Because []any `json:"because"`
}

func anyInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

var errUnreadableReply = errors.New("no JSON array in the reply")

// parseRecs reads a model reply: a JSON array, an object holding one under
// "recommendations", or either one wrapped in code fences or text.
func parseRecs(text string) ([]aiRec, error) {
	s := strings.TrimSpace(text)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "```json"), "```")
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(s), "```"))
	var list []aiRec
	if json.Unmarshal([]byte(s), &list) == nil {
		return list, nil
	}
	var wrapped struct {
		Recommendations []aiRec `json:"recommendations"`
	}
	if json.Unmarshal([]byte(s), &wrapped) == nil && wrapped.Recommendations != nil {
		return wrapped.Recommendations, nil
	}
	i, j := strings.Index(s, "["), strings.LastIndex(s, "]")
	if i < 0 || j <= i {
		return nil, errUnreadableReply
	}
	if err := json.Unmarshal([]byte(s[i:j+1]), &list); err != nil {
		return nil, errUnreadableReply
	}
	return list, nil
}

// recCountMark stands in the prompt for how many titles one request asks for.
const recCountMark = "{{N}}"

const (
	// RecMax is the most titles one request may add to a person's list.
	RecMax = 500
	// recBatch is the most titles asked for in a single call to a service.
	recBatch = 40
	// recRefreshAdd caps what an automatic refresh adds.
	recRefreshAdd = 25
)

// RecRequestsFor estimates how many calls to a service a target needs. About
// half of what a service suggests is usually already seen, owned or listed.
func RecRequestsFor(count int) int {
	if count <= 0 {
		return 0
	}
	return (count*2 + recBatch - 1) / recBatch
}

// recRounds is the most follow-up calls one request may make.
func recRounds(count int) int { return 3 + count/8 }

// Recommend adds titles to a person's running list, asking each service as
// many times as it takes: every call is told what's already listed, and each
// round is saved as it arrives. One provider failing never hides the other.
func (e *Engine) Recommend(ctx context.Context, req RecRequest, report func(string)) error {
	_, err := e.recommend(ctx, req, report)
	return err
}

// recommend is Recommend, also saying whether any service answered (an
// answer with no new titles still counts; every service failing doesn't).
func (e *Engine) recommend(ctx context.Context, req RecRequest, report func(string)) (answered bool, err error) {
	if req.Count <= 0 {
		req.Count = 20
	}
	req.Count = min(req.Count, RecMax)
	providers, err := e.recProviders(req)
	if err != nil {
		return false, err
	}
	if req.Sources == nil {
		req.Sources = e.SavedRecSources(ctx, req.User)
	}
	e.saveLastRecRequest(ctx, req)
	sel := e.resolveRecSources(ctx, req)
	base, err := e.buildPrompt(ctx, req, sel)
	if err != nil {
		return false, err
	}
	skip, err := e.st.SeenSet(ctx, req.User)
	if err != nil {
		return false, err
	}
	ignored, err := e.st.IgnoredSet(ctx, req.User)
	if err != nil {
		return false, err
	}
	have, err := e.st.ArrHaveSet(ctx, sel.arrNames())
	if err != nil {
		return false, err
	}
	// What's already on the list is never added twice, and the service is told.
	listed, err := e.st.RecList(ctx, req.User)
	if err != nil {
		return false, err
	}
	f := recFilter{seen: skip, ignored: ignored, have: have, taken: map[string]bool{}, why: map[string]string{}}
	var onList []string
	for _, c := range listed {
		k := store.RecKey(c.Kind, c.Title)
		f.taken[k] = true
		if !ignored[k] && len(onList) < 400 {
			onList = append(onList, c.Title)
		}
	}
	if len(onList) > 0 {
		base += "\nAlready on the viewer's recommendation list; don't repeat these:\n- " + strings.Join(onList, "\n- ") + "\n"
	}
	promptFor := func(n int) string {
		return strings.Replace(base, recCountMark, strconv.Itoa(n), 1)
	}
	// Ask for plenty: for a heavy viewer most picks are already watched or owned.
	askFor := func(left int) int { return min(recBatch, max(left*3, 20)) }
	// cutShort: the last service stopped partway, with found titles added;
	// the next service is asked for the rest.
	cutShort, found := false, 0
	run := func(p string) string {
		cutShort, found = false, 0
		report("asking " + AIName(p) + "…")
		prompt := promptFor(askFor(req.Count))
		run := &store.RecRun{User: req.User, Provider: p, Prompt: prompt}
		choice := map[string]string{"claude": req.ClaudeModel, "gemini": req.GeminiModel, "openai": req.OpenAIModel}[p]
		var text string
		var recs []aiRec
		var err error
		var attempts []string // every model's failure, not just the last
		for i, model := range e.modelChain(ctx, p, choice) {
			if i > 0 {
				// A second model is worth trying unless the key itself is the problem.
				if isKeyError(err) {
					break
				}
				report(fmt.Sprintf("asking %s with %s…", AIName(p), model))
				e.log.Warn("AI model failed, trying another", "provider", p, "from", run.Model, "to", model, "err", friendlyAIError(p, err))
			}
			run.Model = model
			if text, err = e.askProvider(ctx, p, model, prompt); err == nil {
				if recs, err = parseRecs(text); errors.Is(err, errUnreadableReply) {
					report("asking " + AIName(p) + " again for a tidier reply…")
					var retry string
					if retry, err = e.askProvider(ctx, p, model, prompt+"\n\nReply with only the JSON, nothing else."); err == nil {
						text = retry
						recs, err = parseRecs(retry)
					}
				}
			}
			run.Response = text
			if err == nil {
				break
			}
			attempts = append(attempts, model+": "+err.Error())
			if isRetiredModel(err) {
				e.dropAIModel(ctx, p, model)
			}
		}
		run.ErrorDetail = strings.Join(attempts, "\n\n") // also kept when a later model worked
		if err != nil {
			run.Error = friendlyAIError(p, err)
			if p == "gemini" && strings.Contains(run.ErrorDetail, "free_tier") {
				run.Error = friendlyAIError(p, errors.New(run.ErrorDetail)) // an earlier model says why
			}
			if errors.Is(err, errUnreadableReply) {
				run.ErrorDetail += "\n\nStart of the reply:\n" + truncate(run.Response, 600)
				run.ErrorDetail = strings.TrimSpace(run.ErrorDetail)
			}
			if serr := e.st.SaveRecRun(ctx, run); serr != nil {
				return serr.Error()
			}
			return run.Error
		}
		run.Recs = e.filterRecs(ctx, recs, f, req)
		if serr := e.st.SaveRecRun(ctx, run); serr != nil {
			return serr.Error()
		}
		// Most suggestions can turn out to be things the viewer already has, and
		// one call only returns so many. Keep asking, naming what's been
		// offered, until the list has grown by what was asked for.
		got := len(run.Recs)
		offered := recs
		empty := 0
		for round := 0; round < recRounds(req.Count) && got < req.Count && len(recs) > 0 && empty < 3 && ctx.Err() == nil; round++ {
			report(fmt.Sprintf("%s: %d of %d found so far, asking for more…", AIName(p), got, req.Count))
			var b strings.Builder
			b.WriteString(promptFor(askFor(req.Count-got)) + "\n\nYou already suggested these. The viewer has seen or owns most of them, so suggest different titles, and look further from the obvious picks:\n")
			for _, r := range offered {
				fmt.Fprintf(&b, "- %s\n", r.Title)
			}
			more, merr := e.askProvider(ctx, p, run.Model, b.String())
			if merr != nil && strings.Contains(merr.Error(), "429") && recRatePause > 0 {
				// A free plan allows only a few calls a minute: wait once, then go on.
				report(fmt.Sprintf("%s: %d of %d found so far, waiting a moment…", AIName(p), got, req.Count))
				select {
				case <-ctx.Done():
				case <-time.After(recRatePause):
					more, merr = e.askProvider(ctx, p, run.Model, b.String())
				}
			}
			if merr == nil {
				recs, merr = parseRecs(more)
			}
			if merr != nil {
				// Keep what was found, and say why it stopped short.
				note := fmt.Sprintf("Stopped at %d of %d. %s", got, req.Count, friendlyAIError(p, merr))
				_ = e.st.SetRecRunError(ctx, run.ID, "", strings.TrimSpace(run.ErrorDetail+"\n\n"+note+"\n"+merr.Error()))
				cutShort, found = true, got
				break
			}
			offered = append(offered, recs...)
			left := req
			left.Count = req.Count - got
			add := e.filterRecs(ctx, recs, f, left)
			if len(add) == 0 {
				empty++
				continue
			}
			empty = 0
			if serr := e.st.AddRecs(ctx, run.ID, add); serr != nil {
				return serr.Error()
			}
			got += len(add)
		}
		report(fmt.Sprintf("%s (%s): %d new recommendations", AIName(p), run.Model, got))
		return ""
	}
	// Ask each service in order until one works. A service that fails isn't
	// an error: the next one is asked. Why it failed is kept in the request
	// log, out of the way.
	added := false
	for _, p := range providers {
		if run(p) == "" {
			if !cutShort || req.Count-found < 1 {
				return true, nil
			}
			added = true
			req.Count -= found // the next service fills in the rest
		}
	}
	if added {
		return true, nil
	}
	report("no new titles this time: none of the services answered. It tries again later.")
	return false, nil
}

// CheckRecRequest reports, before a job starts, why a request can't run as
// asked (for example, it would need Claude and that wasn't allowed).
func (e *Engine) CheckRecRequest(req RecRequest) error {
	_, err := e.recProviders(req)
	return err
}

// recProviders lists the services to ask, in turn, until one works: the
// order from Settings (Gemini, OpenAI, Claude unless changed), with a service
// chosen for this request moved to the front. Claude is left out unless the
// person allowed it.
func (e *Engine) recProviders(req RecRequest) ([]string, error) {
	order := e.AIProviders()
	if len(order) == 0 {
		return nil, fmt.Errorf("set GEMINI_API_KEY, OPENAI_API_KEY and/or ANTHROPIC_API_KEY")
	}
	if i := slices.Index(order, req.Provider); i > 0 {
		order = append([]string{req.Provider}, slices.Delete(slices.Clone(order), i, i+1)...)
	}
	var out []string
	for _, p := range order {
		if p != "claude" || req.AllowClaude {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, ErrClaudeNeedsOK
	}
	return out, nil
}

func (e *Engine) askProvider(ctx context.Context, p, model, prompt string) (string, error) {
	switch p {
	case "claude":
		return e.askClaude(ctx, model, prompt)
	case "gemini":
		return e.askGemini(ctx, model, prompt)
	case "openai":
		return e.askOpenAI(ctx, model, prompt)
	}
	return "", fmt.Errorf("unknown provider %q", p)
}

func isKeyError(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	for _, w := range []string{"401", "403", "invalid x-api-key", "api key not valid", "api_key_invalid", "incorrect api key", "permission"} {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// friendlyAIError turns a provider failure into one plain sentence.
func friendlyAIError(p string, err error) string {
	name := AIName(p)
	s := strings.ToLower(err.Error())
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	switch {
	case errors.Is(err, errUnreadableReply):
		return name + "'s reply couldn't be read, even after asking again."
	case isKeyError(err):
		return name + " rejected the API key. Check it in Settings."
	case isRetiredModel(err):
		return name + "'s model isn't available. Choose another model in Settings."
	case p == "gemini" && has("free_tier"):
		return "Your Gemini API key is on Google's free tier, which doesn't allow this. Turn on billing for the key in Google AI Studio. A Gemini app subscription doesn't cover the API."
	case has("insufficient_quota", "credit balance", "exceeded your current quota, please check your plan and billing") && p != "gemini":
		return "Your " + name + " account is out of credit. Add credit with " + name + ", or leave it: the other services are still tried."
	case has("429", "quota", "credit", "rate limit"):
		return name + " is limiting how often it can be asked. Try again later."
	case has("529", "503", "overloaded", "unavailable"):
		return name + " is busy right now. Try again in a few minutes."
	case has("deadline", "timeout"):
		return name + " didn't answer in time."
	case has("400"):
		return name + " didn't accept the request for this model. Choose another model."
	case has("blocked", "safety", "refus"):
		return name + " declined this request."
	}
	return name + "'s request failed."
}

func isRetiredModel(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "404") && (strings.Contains(s, "model") || strings.Contains(s, "not_found"))
}

// recTopUpRounds is how many extra times a service is asked when too few of
// its suggestions were new to the viewer.
const recTopUpRounds = 2

type recFilter struct {
	seen, ignored, have map[string]bool
	taken               map[string]bool   // already listed, or kept earlier in this request
	why                 map[string]string // the viewer's titles, to their IMDb ids
}

// recRatePause is how long to wait when a service says to slow down mid-list.
var recRatePause = 40 * time.Second

func (e *Engine) filterRecs(ctx context.Context, in []aiRec, f recFilter, req RecRequest) []store.Rec {
	var out []store.Rec
	dup := map[string]bool{}
	for _, r := range in {
		kind := strings.ToLower(strings.TrimSpace(r.Kind))
		if kind == "tv" || kind == "series" || kind == "tv show" {
			kind = "show"
		}
		if kind != "movie" && kind != "show" || strings.TrimSpace(r.Title) == "" {
			continue
		}
		if req.Kind == "movie" && kind != "movie" || req.Kind == "show" && kind != "show" {
			continue
		}
		year := anyInt(r.Year)
		key := kind + "|" + store.NormTitle(r.Title) + "|"
		rk := store.RecKey(kind, r.Title)
		if dup[key] || f.taken[rk] || f.seen[key+strconv.Itoa(year)] || (kind == "show" && f.seen[key]) || f.ignored[rk] || f.have[rk] {
			continue
		}
		dup[key] = true
		inPlex, _ := e.st.InPlex(ctx, kind, r.Title, year)
		rec := store.Rec{Kind: kind, Title: strings.TrimSpace(r.Title), Year: year, Reason: r.Reason,
			IMDB: strings.TrimSpace(r.IMDB), TMDB: anyInt(r.TMDB), TVDB: anyInt(r.TVDB), InPlex: inPlex}
		if !strings.HasPrefix(rec.IMDB, "tt") {
			rec.IMDB = ""
		}
		rec.Because = e.recWhy(ctx, r.Because, f.why)
		e.fillRecDetails(ctx, &rec)
		if req.OnlyMine && len(e.cfg.MyServices) > 0 && !rec.InPlex {
			mine := false
			for _, p := range rec.Providers {
				mine = mine || e.IsMyService(p)
			}
			if !mine {
				continue
			}
		}
		if f.taken != nil {
			f.taken[rk] = true
		}
		out = append(out, rec)
		if len(out) >= req.Count {
			break
		}
	}
	return out
}

func postJSON(ctx context.Context, url string, hdr map[string]string, in, out any) error {
	b, _ := json.Marshal(in)
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	resp, err := aiHTTP.Do(r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s: %s", resp.Status, truncate(string(body), 400))
	}
	return json.Unmarshal(body, out)
}

// recSchema makes Claude return the list as structured data instead of prose.
// (Forcing a tool call is rejected by current Claude models.)
var recSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"recommendations": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":    map[string]any{"type": "string", "enum": []string{"movie", "show"}},
					"title":   map[string]any{"type": "string"},
					"year":    map[string]any{"type": "integer"},
					"imdb_id": map[string]any{"type": "string"},
					"tmdb_id": map[string]any{"type": "integer"},
					"tvdb_id": map[string]any{"type": "integer"},
					"reason":  map[string]any{"type": "string"},
					"because": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required":             []string{"kind", "title", "year", "imdb_id", "tmdb_id", "tvdb_id", "reason", "because"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"recommendations"},
	"additionalProperties": false,
}

func (e *Engine) askClaude(ctx context.Context, model, prompt string) (string, error) {
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
	}
	body := map[string]any{"model": model, "max_tokens": 16000, "system": recSystem,
		"output_config": map[string]any{"format": map[string]any{"type": "json_schema", "schema": recSchema}},
		"messages":      []map[string]any{{"role": "user", "content": prompt}}}
	hdr := map[string]string{"x-api-key": e.cfg.AnthropicKey, "anthropic-version": "2023-06-01"}
	err := postJSON(ctx, e.cfg.AnthropicURL+"/v1/messages", hdr, body, &out)
	if err != nil && strings.HasPrefix(err.Error(), "400") {
		// The model wouldn't take the structured-output request (an older
		// model, or a rule that changed): ask plainly. The prompt already
		// requires JSON, and the reply reader copes with extra text.
		delete(body, "output_config")
		err = postJSON(ctx, e.cfg.AnthropicURL+"/v1/messages", hdr, body, &out)
	}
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
		return "", fmt.Errorf("empty reply (stop reason %q)", out.StopReason)
	}
	if out.StopReason == "max_tokens" {
		return "", errors.New("Claude's reply was cut off before it finished")
	}
	return b.String(), nil
}

func (e *Engine) askGemini(ctx context.Context, model, prompt string) (string, error) {
	var out struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	err := postJSON(ctx, e.cfg.GeminiURL+"/v1beta/models/"+model+":generateContent",
		map[string]string{"x-goog-api-key": e.cfg.GeminiKey},
		map[string]any{
			"systemInstruction": map[string]any{"parts": []map[string]string{{"text": recSystem}}},
			"contents":          []map[string]any{{"role": "user", "parts": []map[string]string{{"text": prompt}}}},
			"generationConfig":  map[string]any{"responseMimeType": "application/json", "temperature": 0.8},
		}, &out)
	if err != nil {
		return "", err
	}
	if out.PromptFeedback.BlockReason != "" {
		return "", fmt.Errorf("blocked by Gemini: %s", out.PromptFeedback.BlockReason)
	}
	var b strings.Builder
	for _, c := range out.Candidates {
		for _, p := range c.Content.Parts {
			b.WriteString(p.Text)
		}
		if b.Len() > 0 {
			break
		}
	}
	if b.Len() == 0 {
		return "", fmt.Errorf("empty reply from Gemini")
	}
	return b.String(), nil
}

func (e *Engine) askOpenAI(ctx context.Context, model, prompt string) (string, error) {
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
				Refusal string `json:"refusal"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	body := map[string]any{"model": model,
		"messages":        []map[string]string{{"role": "system", "content": recSystem}, {"role": "user", "content": prompt}},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "recommendations", "schema": recSchema, "strict": true}}}
	hdr := map[string]string{"Authorization": "Bearer " + e.cfg.OpenAIKey}
	err := postJSON(ctx, e.cfg.OpenAIURL+"/v1/chat/completions", hdr, body, &out)
	if err != nil && strings.HasPrefix(err.Error(), "400") {
		// The model wouldn't take the structured reply: ask plainly. The
		// prompt already requires JSON, and the reply reader copes.
		delete(body, "response_format")
		err = postJSON(ctx, e.cfg.OpenAIURL+"/v1/chat/completions", hdr, body, &out)
	}
	if err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", errors.New("empty reply from OpenAI")
	}
	c := out.Choices[0]
	if c.Message.Refusal != "" {
		return "", errors.New("OpenAI refused this request")
	}
	if c.FinishReason == "length" {
		return "", errors.New("OpenAI's reply was cut off before it finished")
	}
	if c.Message.Content == "" {
		return "", fmt.Errorf("empty reply (finish reason %q)", c.FinishReason)
	}
	return c.Message.Content, nil
}
