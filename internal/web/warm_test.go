package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestHomeWarmOrder(t *testing.T) {
	got := homeWarmOrder("Mike", []store.NameCount{{Name: "Melissa"}, {Name: "mike"}, {Name: "Kid"}})
	want := []string{"", "Mike", "Melissa", "Kid"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// Warm builds every visible person's home page answers, not only the main
// person's, so a first visit to /?user=Melissa after a restart doesn't wait.
func TestWarmCoversEveryVisiblePerson(t *testing.T) {
	old := warmDelay
	warmDelay = 0
	t.Cleanup(func() { warmDelay = old })
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	for i, user := range []string{"Mike", "Melissa", "Melissa", "Kid"} {
		m := model.Media{Kind: model.Movie, Title: fmt.Sprintf("Film %d", i), Year: 2000 + i}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordPlay(ctx, m.ID, user, time.Now().Add(-time.Duration(i+1)*time.Hour), "test", "", false); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(ctx, cfg, st, nil, nil, log)
	s := New(cfg, st, eng, log)
	s.Warm(ctx)

	for _, user := range []string{"", "Mike", "Melissa", "Kid"} {
		activityCache.Lock()
		_, ok := activityCache.m[fmt.Sprintf("%p|%s", st, user)]
		activityCache.Unlock()
		if !ok {
			t.Errorf("%q: activity not warmed", user)
		}
		if v, _ := st.GetKV(ctx, "stats_saved|"+user); v == "" {
			t.Errorf("%q: totals not worked out and saved", user)
		}
	}
}

// The home page waits at most homeWait for a first heatmap, then says it is
// on its way, and the page renders that.
func TestActivityAndContinueWatchingPendingOnHome(t *testing.T) {
	h, st := newTestServer(t, "")
	key := fmt.Sprintf("%p|%s", st, "Melissa")
	slow := make(chan struct{})
	activityCache.Lock()
	delete(activityCache.m, key)
	activityCache.busy[key] = slow // a first count already under way
	activityCache.Unlock()
	t.Cleanup(func() {
		activityCache.Lock()
		delete(activityCache.busy, key)
		activityCache.Unlock()
		close(slow)
	})
	s := &Server{st: st}
	start := time.Now()
	a := s.activity(context.Background(), "Melissa")
	if a == nil || !a.Pending {
		t.Fatalf("activity: %+v", a)
	}
	if took := time.Since(start); took > homeWait+2*time.Second {
		t.Fatalf("waited %v", took)
	}
	w := newClient(t, h, "10.0.0.1").get("/?user=Melissa")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Counting plays") {
		t.Fatalf("home page: %d, pending heatmap not shown", w.Code)
	}
}
