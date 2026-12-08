package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestUnmarkSeasonAndEpisode(t *testing.T) {
	ctx := context.Background()
	eng, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{})
	var eps []model.Media
	for i := 1; i <= 3; i++ {
		m := model.Media{Kind: model.Episode, ShowTitle: "Normal People", Season: 1, Episode: i, Title: "Ep"}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		eps = append(eps, m)
		st.RecordPlay(ctx, m.ID, "alice", time.Unix(1700000000+int64(i)*86400, 0), "plex", "", false)
		st.RecordPlay(ctx, m.ID, "bob", time.Unix(1700000000+int64(i)*86400, 0), "plex", "", false)
	}
	if _, err := eng.PlanUnmark(ctx, MarkRequest{Kind: "season", Show: "Normal People", Season: 1}); err == nil {
		t.Fatal("a person must be chosen")
	}
	// One episode first, from its own page.
	plan, err := eng.PlanUnmark(ctx, MarkRequest{Kind: "episode", MediaID: eps[1].ID, User: "alice"})
	if err != nil || plan.Plays != 1 {
		t.Fatalf("episode plan: %+v %v", plan, err)
	}
	if msg, err := eng.Unmark(ctx, MarkRequest{Kind: "episode", MediaID: eps[1].ID, User: "alice"}); err != nil || !strings.Contains(msg, "removed 1 play") {
		t.Fatalf("%q %v", msg, err)
	}
	// Then the rest of the season.
	plan, _ = eng.PlanUnmark(ctx, MarkRequest{Kind: "season", Show: "Normal People", Season: 1, User: "alice"})
	if plan.Plays != 2 || plan.Items != 2 {
		t.Fatalf("season plan: %+v", plan)
	}
	if _, err := eng.Unmark(ctx, MarkRequest{Kind: "season", Show: "Normal People", Season: 1, User: "alice"}); err != nil {
		t.Fatal(err)
	}
	if s, _ := st.Stats(ctx, "alice"); s.Episodes != 0 {
		t.Fatalf("alice still has %d episodes", s.Episodes)
	}
	if s, _ := st.Stats(ctx, "bob"); s.Episodes != 3 {
		t.Fatalf("bob's plays must be left alone: %d", s.Episodes)
	}
	// An import doesn't bring a removed play back; marking it again does.
	if ok, _ := st.RecordPlay(ctx, eps[0].ID, "alice", time.Unix(1700000000+86400+600, 0), "trakt-pull", "", false); ok {
		t.Fatal("an import re-added a removed play")
	}
	if ok, _ := st.RecordPlay(ctx, eps[0].ID, "alice", time.Unix(1700000000+86400, 0), "manual", "", false); !ok {
		t.Fatal("marking it watched again should work")
	}
}
