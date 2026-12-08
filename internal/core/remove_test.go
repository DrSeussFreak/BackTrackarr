package core

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// removerSink records removals. whole makes it remove whole titles only.
type removerSink struct {
	name  string
	whole bool
	mu    sync.Mutex
	got   [][]model.Event
}

func (f *removerSink) Name() string                                     { return f.name }
func (f *removerSink) Label() string                                    { return "Fake " + f.name }
func (f *removerSink) Kind() string                                     { return f.name }
func (f *removerSink) Configured() bool                                 { return true }
func (f *removerSink) Ready(context.Context) bool                       { return true }
func (f *removerSink) Send(context.Context, model.Event) error          { return nil }
func (f *removerSink) SendHistory(context.Context, []model.Event) error { return nil }
func (f *removerSink) RemovesWholeItem() bool                           { return f.whole }
func (f *removerSink) RemoveHistory(_ context.Context, evs []model.Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, append([]model.Event(nil), evs...))
	return nil
}

func (f *removerSink) removed() []model.Event {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []model.Event
	for _, b := range f.got {
		out = append(out, b...)
	}
	return out
}

// plainSink can't remove plays: its RemoveHistory hides the embedded one.
type plainSink struct{ removerSink }

func (p *plainSink) RemoveHistory() {}

func TestRemovePlaysQueuesRemovalForServices(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	dated := &removerSink{name: "dated"}
	whole := &removerSink{name: "whole", whole: true}
	cfg := &config.Config{WatchedPercent: 80}
	e := New(ctx, cfg, st, nil, []sinks.Sink{dated, whole}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	movie := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{TMDB: 949}}
	secret := model.Media{Kind: model.Movie, Title: "Secret", IDs: model.IDs{TMDB: 7}}
	for _, m := range []*model.Media{&movie, &secret} {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	t1, t2 := time.Unix(1700000000, 0), time.Unix(1700000000+30*86400, 0)
	st.RecordPlay(ctx, movie.ID, "alice", t1, "plex", "", false)
	st.RecordPlay(ctx, movie.ID, "alice", t2, "plex", "", false)
	st.RecordPlay(ctx, secret.ID, "alice", t1, "plex", "", true)
	rows, _ := st.SelectPlays(ctx, store.PlaySel{MediaID: movie.ID, User: "alice", Season: -1, Episode: -1})
	if len(rows) != 2 {
		t.Fatalf("plays: %+v", rows)
	}

	// One play of two: the dated service removes it, the whole-title one
	// leaves the title alone because it is still watched here.
	n, services, err := e.RemovePlays(ctx, []int64{rows[0].ID})
	if err != nil || n != 1 || strings.Join(services, ",") != "Fake dated" {
		t.Fatalf("remove one: %d %v %v", n, services, err)
	}
	drain(t, e, dated)
	drain(t, e, whole)
	if got := dated.removed(); len(got) != 1 || !got[0].At.Equal(t1) || got[0].Media.IDs.TMDB != 949 || got[0].User != "alice" {
		t.Fatalf("dated got %+v", got)
	}
	if got := whole.removed(); len(got) != 0 {
		t.Fatalf("whole-title service must wait for the last play: %+v", got)
	}

	// Mark as unwatched shows where the rest goes, then removes it there.
	req := MarkRequest{Kind: "movie", MediaID: movie.ID, User: "alice"}
	plan, err := e.PlanUnmark(ctx, req)
	if err != nil || strings.Join(plan.Services, ",") != "Fake dated,Fake whole" || plan.NotSent != "" {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	msg, err := e.Unmark(ctx, req)
	if err != nil || !strings.Contains(msg, "Also removing it from Fake dated, Fake whole") {
		t.Fatalf("%q %v", msg, err)
	}
	drain(t, e, dated)
	drain(t, e, whole)
	if got := dated.removed(); len(got) != 2 || !got[1].At.Equal(t2) {
		t.Fatalf("dated got %+v", got)
	}
	if got := whole.removed(); len(got) != 1 || got[0].Media.Title != "Heat" {
		t.Fatalf("whole got %+v", got)
	}

	// A private play was never sent, so it isn't removed anywhere else.
	req = MarkRequest{Kind: "movie", MediaID: secret.ID, User: "alice"}
	plan, _ = e.PlanUnmark(ctx, req)
	if len(plan.Services) != 0 || !strings.Contains(plan.NotSent, "private") {
		t.Fatalf("private plan: %+v", plan)
	}
	if _, err := e.Unmark(ctx, req); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*removerSink{dated, whole} {
		if row, _ := st.NextOutbox(ctx, s.name); row != nil {
			t.Fatalf("%s: a private play was queued: %s", s.name, row.Payload)
		}
	}
	if s, _ := st.Stats(ctx, "alice"); s.Movies != 0 {
		t.Fatalf("alice still has %d movies", s.Movies)
	}
}

func TestRemovePlaysSkipsPeopleNotSentAndNonRemovers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	plain := &plainSink{removerSink{name: "plain"}}
	cfg := &config.Config{WatchedPercent: 80, ScrobbleUsers: []string{"bob"}}
	e := New(ctx, cfg, st, nil, []sinks.Sink{plain}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m := model.Media{Kind: model.Movie, Title: "Heat", IDs: model.IDs{TMDB: 949}}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	st.RecordPlay(ctx, m.ID, "alice", time.Unix(1700000000, 0), "plex", "", false)
	st.RecordPlay(ctx, m.ID, "bob", time.Unix(1700000000, 0), "plex", "", false)

	plan, _ := e.PlanUnmark(ctx, MarkRequest{Kind: "movie", MediaID: m.ID, User: "alice"})
	if len(plan.Services) != 0 || !strings.Contains(plan.NotSent, "aren't sent") {
		t.Fatalf("alice plan: %+v", plan)
	}
	plan, _ = e.PlanUnmark(ctx, MarkRequest{Kind: "movie", MediaID: m.ID, User: "bob"})
	if len(plan.Services) != 0 || !strings.Contains(plan.NotSent, "can't have plays removed") {
		t.Fatalf("bob plan: %+v", plan)
	}
	if _, err := e.Unmark(ctx, MarkRequest{Kind: "movie", MediaID: m.ID, User: "bob"}); err != nil {
		t.Fatal(err)
	}
	if row, _ := st.NextOutbox(ctx, "plain"); row != nil {
		t.Fatalf("a service that can't remove plays was queued: %s", row.Payload)
	}
}
