package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestRecsPageIgnoreRestoreAndLinks(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80,
		AnthropicKey: "test-key", AnthropicModel: "claude-new-9", GeminiModel: "g", StreamingRegion: "US", RecRefresh: 24 * time.Hour,
		Arr: []config.ArrInstance{{Kind: "radarr", Name: "radarr"}, {Kind: "radarr", Name: "radarr2", Adult: true}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log).Handler()
	ctx := context.Background()
	run := &store.RecRun{User: "", Provider: "claude", Model: "m", Prompt: "p", Recs: []store.Rec{
		{Kind: "movie", Title: "Paths of Glory", Year: 1957, Reason: "Kubrick", Providers: []string{"YouTube TV", "Kanopy", "Magnolia Selects Amazon Channel", "Obscure Stream", "Tubi TV", "Hoopla"}},
		{Kind: "show", Title: "Red Dwarf", Year: 1988, Reason: "Sci-fi"},
	}}
	if err := st.SaveRecRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	failed := &store.RecRun{User: "", Provider: "gemini", Model: "g", Prompt: "p", Error: "Gemini is busy right now. Try again in a few minutes.", ErrorDetail: `503: {"error": "overloaded"}`}
	if err := st.SaveRecRun(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if err := st.SetKV(ctx, "ai_models|claude", `{"at":`+strconv.FormatInt(time.Now().Unix(), 10)+`,"key":"`+core.AIKeyHash("test-key")+`","models":[{"id":"claude-new-9","name":"Claude New 9"},{"id":"claude-mid-8","name":"Claude Mid 8"}]}`); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.0.4.1")
	body := c.get("/recs").Body.String()
	for _, want := range []string{
		`href="https://tv.youtube.com/search?q=Paths&#43;of&#43;Glory"`,
		`href="https://www.kanopy.com/search?query=Paths&#43;of&#43;Glory"`,
		`href="https://tubitv.com/search/Paths%20of%20Glory"`,
		`href="https://www.amazon.com/s?i=instant-video&amp;k=Paths&#43;of&#43;Glory"`,
		`href="https://www.justwatch.com/us/search?q=Paths&#43;of&#43;Glory"`,
		`+ 2 more`, `/recs/` + strconv.FormatInt(run.Recs[0].ID, 10) + `/ignore`,
		"Gemini is busy right now.", "none of the AI services answered", "Passed to the next service", "Sources used: 3 of 4",
		`name="allow_claude"`, `<option value="claude">Claude first</option>`, `<option value="auto">In order: Claude</option>`, `/watched" class="inline"><button`, "Claude is never used unless you tick",
		`<select name="claude_model">`, `<option value="">From Settings (claude-new-9)</option>`, `<option value="claude-mid-8" >Claude Mid 8 (claude-mid-8)</option>`,
		`value="arr:radarr" checked`, `value="arr:radarr2" >`, "Refreshes on its own every 24 hours",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	if strings.Contains(body, `<p class="bad small">503`) {
		t.Error("raw error text should be tucked into details")
	}

	w := c.form("/recs/"+strconv.FormatInt(run.Recs[0].ID, 10)+"/ignore", nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("ignore: %d", w.Code)
	}
	body = c.get("/recs").Body.String()
	if strings.Contains(body, "Kubrick") || !strings.Contains(body, "Red Dwarf") || !strings.Contains(body, "1 title ignored, which won't be recommended") {
		t.Fatal("an ignored title should leave the list and appear under Ignored")
	}
	w = c.form("/recs/unignore", url.Values{"user": {""}, "kind": {"movie"}, "norm": {store.NormTitle("Paths of Glory")}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("restore: %d", w.Code)
	}
	if body = c.get("/recs").Body.String(); !strings.Contains(body, "Kubrick") {
		t.Fatal("a restored title should show again")
	}

	// Claude needs an explicit OK: without it nothing starts.
	w = c.form("/recs", url.Values{"user": {""}, "provider": {"claude"}})
	if w.Code != http.StatusSeeOther {
		t.Fatalf("claude without OK: %d", w.Code)
	}
	if body = c.get("/recs").Body.String(); !strings.Contains(body, "Nothing was sent") {
		t.Fatal("asking for Claude without the OK should explain and send nothing")
	}
	if runs, _ := st.RecRuns(ctx, 10); len(runs) != 2 {
		t.Fatalf("a request without the OK must not run: %d runs", len(runs))
	}

	// Already watched takes it off the list; Set aside is only for ignored titles.
	w = c.form("/recs/"+strconv.FormatInt(run.Recs[1].ID, 10)+"/watched", nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("watched: %d", w.Code)
	}
	if body = c.get("/recs").Body.String(); strings.Contains(body, "Sci-fi") || strings.Contains(body, "already watched 20") {
		t.Fatal("an already-watched title should leave the list and not show under Set aside")
	}

	// Each person sees only their own runs. (The Jobs panel is shared, and may
	// still show the background job recording Red Dwarf's episodes.)
	if body = withoutJobs(c.get("/recs?user=Someone").Body.String()); strings.Contains(body, "Red Dwarf") || !strings.Contains(body, "No recommendations yet") {
		t.Fatal("another person's page should be empty")
	}
	if w := c.form("/recs", url.Values{"user": {"x"}, "src_shown": {"1"}, "claude_model": {"claude-mid-8"}, "gemini_model": {"bad model!"}}); !strings.HasPrefix(w.Header().Get("Location"), "/recs?user=x") {
		t.Fatalf("no sources chosen should send them back: %s", w.Header().Get("Location"))
	}
	if v, _ := st.GetKV(ctx, "ai_model_choice|claude"); v != "claude-mid-8" {
		t.Fatalf("picked model not remembered: %q", v)
	}
	if v, _ := st.GetKV(ctx, "ai_model_choice|gemini"); v != "" {
		t.Fatalf("a malformed model name must be dropped: %q", v)
	}
	if body = c.get("/recs").Body.String(); !strings.Contains(body, `<option value="claude-mid-8" selected>`) {
		t.Fatal("the picked model should be selected")
	}
}

func TestRecsListPagesSortsAndBulk(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80,
		GeminiKey: "g", GeminiModel: "g", StreamingRegion: "US", TMDBKey: "t",
		Arr: []config.ArrInstance{{Kind: "radarr", Name: "radarr"}, {Kind: "radarr", Name: "radarr-4k"}, {Kind: "sonarr", Name: "sonarr"}}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log).Handler()
	ctx := context.Background()
	run := &store.RecRun{User: "", Provider: "gemini", Model: "g", Prompt: "p"}
	for i := 0; i < 120; i++ {
		c := store.Rec{Kind: "movie", Title: "Film " + strconv.Itoa(1000+i), Year: 1950 + i%60, Reason: "why " + strconv.Itoa(i), Detailed: true}
		if i%2 == 1 {
			c.Kind = "show"
		}
		run.Recs = append(run.Recs, c)
	}
	run.Recs[7] = store.Rec{Kind: "movie", Title: "Top Pick", Year: 1999, Reason: "Same director.", IMDB: "tt0000007", TMDB: 7, Detailed: true,
		Overview: "A plot in one line.", TMDBRating: 8.1, TMDBVotes: 15234, IMDBRating: 9.3, IMDBVotes: 2_400_000, RT: "97%",
		Because: []store.RecWhy{{Title: "Heat", IMDB: "tt0113277"}, {Title: "Some Other"}}}
	if err := st.SaveRecRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.0.4.2")
	body := c.get("/recs").Body.String()
	for _, want := range []string{
		"120 titles", "1 to 50 of 120 · page 1 of 3", `href="/recs?page=2&amp;user=#list"`, "Film 1119", `max="500"`,
		`<select name="movie_instance" class="rec-default"><option>radarr</option><option>radarr-4k</option></select>`,
		`<select name="show_instance" class="rec-default"><option>sonarr</option></select>`,
		`<button class="ghost">Add to sonarr</button>`, `name="do" value="add"`, "put a free OMDb key",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page 1 is missing %q", want)
		}
	}
	if strings.Contains(body, "Top Pick") {
		t.Error("the newest titles come first, so an early one belongs on a later page")
	}
	body = c.get("/recs?sort=rating&kind=movie").Body.String()
	for _, want := range []string{
		"61 of 120 titles", "Top Pick", "A plot in one line.", `https://www.imdb.com/title/tt0000007/ratings/`, "IMDb 9.3", "2.4M votes",
		"Rotten Tomatoes 97%", `https://www.themoviedb.org/movie/7`, "TMDB 8.1", "15k votes", "Same director.",
		`<a href="https://www.imdb.com/title/tt0113277/" target="_blank" rel="noopener">Heat</a>`,
		`<a href="https://www.imdb.com/find/?s=tt&amp;q=Some&#43;Other" target="_blank" rel="noopener">Some Other</a>`,
		`sort=rating`, `<option value="rating" selected>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rated view is missing %q", want)
		}
	}
	if strings.Index(body, "Top Pick") > strings.Index(body, "Film 1118") || strings.Contains(body, "Film 1119") {
		t.Error("highest rated should lead, and shows should be filtered out")
	}

	// The default instance is remembered and leads each picker.
	if w := c.form("/recs/defaults", url.Values{"movie_instance": {"radarr-4k"}}); w.Code != http.StatusNoContent {
		t.Fatalf("defaults: %d", w.Code)
	}
	if body = c.get("/recs").Body.String(); !strings.Contains(body, `<option>radarr-4k</option><option>radarr</option>`) {
		t.Error("the saved default should come first")
	}

	// Bulk: ignore two ticked titles at once.
	ids := url.Values{"user": {""}, "do": {"ignore"}, "id": {strconv.FormatInt(run.Recs[119].ID, 10), strconv.FormatInt(run.Recs[118].ID, 10)}}
	if w := c.form("/recs/bulk", ids); w.Code != http.StatusSeeOther {
		t.Fatalf("bulk: %d", w.Code)
	}
	body = c.get("/recs").Body.String()
	if strings.Contains(body, `<b>Film 1119</b>`) || !strings.Contains(body, "118 titles") || !strings.Contains(body, "Ignored 2 titles") {
		t.Error("ticked titles should leave the list together")
	}
	if w := c.form("/recs/bulk", url.Values{"user": {""}, "do": {"add"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("empty bulk: %d", w.Code)
	}
	if body = c.get("/recs").Body.String(); !strings.Contains(body, "Tick at least one title first.") {
		t.Error("nothing ticked should say so")
	}
}

// withoutJobs drops the shared Jobs panel from a page.
func withoutJobs(body string) string {
	i := strings.Index(body, `id="jobs-panel"`)
	if i < 0 {
		return body
	}
	j := strings.Index(body[i:], "</section>")
	if j < 0 {
		return body[:i]
	}
	return body[:i] + body[i+j:]
}
