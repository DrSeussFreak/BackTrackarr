package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func ratingOf(t *testing.T, e *Engine, id int64, user string) (float64, string) {
	t.Helper()
	list, err := e.st.MediaRatings(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list {
		if r.User == user {
			return r.Rating, r.Source
		}
	}
	return 0, ""
}

func TestPlexRatingsAreTheSourceOfTruth(t *testing.T) {
	ctx := context.Background()
	f := newFakePlex("srvA") // Heat is rated 9 in Plex, Ronin is unrated
	eng, st, _ := testEngine(t, f, &config.Config{})
	heat := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	ronin := model.Media{Kind: model.Movie, Title: "Ronin", Year: 1998, IDs: model.IDs{IMDB: "tt0122690"}}
	for _, m := range []*model.Media{&heat, &ronin} {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	// Trakt said 7 for Heat and 6 for Ronin.
	st.SetRatingKeepNewestFrom(ctx, heat.ID, "alice", 7, time.Now().Unix(), "trakt-import")
	st.SetRatingKeepNewestFrom(ctx, ronin.ID, "alice", 6, 100, "trakt-import")

	msg, err := eng.SyncRatings(ctx, noReport)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "2 ratings read") || !strings.Contains(msg, "2 were different") {
		t.Fatalf("summary: %s", msg)
	}
	// Plex wins where it has a rating, even over a newer one from elsewhere.
	if r, src := ratingOf(t, eng, heat.ID, "alice"); r != 9 || src != "plex-sync" {
		t.Fatalf("Heat for alice: %v from %q", r, src)
	}
	if r, _ := ratingOf(t, eng, heat.ID, "bob"); r != 9 {
		t.Fatalf("each Plex user's own rating is read: bob has %v", r)
	}
	// Where Plex has none, the rating here is kept.
	if r, src := ratingOf(t, eng, ronin.ID, "alice"); r != 6 || src != "trakt-import" {
		t.Fatalf("Ronin for alice: %v from %q", r, src)
	}
	if len(f.writes) != 0 {
		t.Fatalf("a sync must only read Plex: %v", f.writes)
	}
	// Nothing changed since: the next sync updates nothing.
	if _, err := eng.SyncRatings(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	if last := eng.LastRatingSync(ctx); last == nil || last.Checked != 2 || last.Copied != 0 {
		t.Fatalf("second sync: %+v", last)
	}

	// Filling: only what Plex is missing, only on the owner's account.
	for _, row := range [][]any{{"10", "Heat", 1995}, {"11", "Ronin", 1998}} {
		st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,year,data,seen_at) VALUES('srvA',?,'Movies','movie',?,?,?,1)`,
			row[0], row[1], row[2], packForTest(t, `{}`))
	}
	gone := model.Media{Kind: model.Movie, Title: "Not In Plex", Year: 2001, IDs: model.IDs{IMDB: "tt9"}}
	st.UpsertMedia(ctx, &gone)
	st.SetRatingFrom(ctx, gone.ID, "alice", 5, time.Now(), "simkl-import")
	st.SetRatingFrom(ctx, ronin.ID, "bob", 3, time.Now(), "trakt-import") // someone else's rating never goes to Plex

	plan, err := eng.PlanRatingFill(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Owner != "alice" || plan.Count != 1 || plan.Skipped != 1 || plan.NotFound != 1 || plan.Examples[0] != "Ronin (1998): 6" {
		t.Fatalf("plan: %+v", plan)
	}
	if len(f.writes) != 0 {
		t.Fatalf("the preview changed Plex: %v", f.writes)
	}
	if _, err := eng.FillPlexRatings(ctx, noReport); err != nil {
		t.Fatal(err)
	}
	if len(f.writes) != 1 || !strings.HasPrefix(f.writes[0], "PUT /:/rate?") || !strings.Contains(f.writes[0], "key=11") ||
		!strings.Contains(f.writes[0], "rating=6") || !strings.HasSuffix(f.writes[0], " ownertok") {
		t.Fatalf("writes: %v", f.writes)
	}
	// Plex now echoes the rating back by webhook. It isn't news: nothing changes.
	echo := model.Event{Action: model.ActRate, Media: ronin, User: "alice", Owner: true, Rating: 6, At: time.Now(), Source: "plex-webhook"}
	if err := eng.Ingest(ctx, echo, true); err != nil {
		t.Fatal(err)
	}
	if _, src := ratingOf(t, eng, ronin.ID, "alice"); src != "trakt-import" {
		t.Fatalf("an echoed rating rewrote its source to %q", src)
	}
	// Done: nothing is left to fill, and Heat's Plex rating was never replaced.
	if plan, _ := eng.PlanRatingFill(ctx); plan.Count != 0 || plan.Skipped != 2 {
		t.Fatalf("after filling: %+v", plan)
	}
	if f.items["10"]["userRating"] != 9 {
		t.Fatalf("Heat's Plex rating changed: %v", f.items["10"]["userRating"])
	}
}
