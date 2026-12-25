package core

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// An old special imported with only a name and a number is not the new one
// that has its number now, unless it was played about when the new one aired.
func TestOldSpecialWithNoIDs(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		watched time.Time
		same    bool
	}{
		{"watched years before", time.Date(2022, 12, 15, 20, 0, 0, 0, time.UTC), false},
		{"watched the week before its date", time.Date(2026, 12, 17, 20, 0, 0, 0, time.UTC), true},
		{"watched after it aired", time.Date(2026, 12, 25, 20, 0, 0, 0, time.UTC), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakePlex("m1")
			f.add(map[string]any{"ratingKey": "900", "type": "episode", "guid": "plex://episode/new", "title": "The Film", "grandparentTitle": "Haunted (2019)",
				"grandparentRatingKey": "800", "parentIndex": 0, "index": 17, "year": 2026, "originallyAvailableAt": "2026-12-24", "Guid": []any{map[string]any{"id": "tvdb://222"}}})
			f.add(map[string]any{"ratingKey": "800", "type": "show", "title": "Haunted (2019)", "guid": "plex://show/h", "Guid": []any{map[string]any{"id": "tvdb://5"}}})
			e, st, _ := testEngine(t, f, nil)
			old := model.Media{Kind: model.Episode, ShowTitle: "Haunted (2019)", Title: "Episode 17", Year: 2019, Episode: 17, ShowIDs: model.IDs{TVDB: 5}}
			if err := st.UpsertMedia(ctx, &old); err != nil {
				t.Fatal(err)
			}
			st.RecordPlay(ctx, old.ID, "Me", c.watched, "simkl-import", "", false)

			// Before the new one is played, the old play doesn't count as a watch
			// of the new file.
			r := store.DeleteRule{TVDB: 5}
			w, err := st.EpisodeWatches(ctx, r, map[int]store.Special{17: {TVDB: 222, Aired: "2026-12-24T20:00:00Z"}})
			if err != nil || (len(w[[2]int{0, 17}]) == 1) != c.same {
				t.Fatalf("watches for auto-delete: %v %v", w, err)
			}
			if err := e.HandlePlexWebhook(ctx, []byte(fmt.Sprintf(newSpecial, "media.scrobble", 5700000, ""))); err != nil {
				t.Fatal(err)
			}
			got, _ := st.GetMedia(ctx, old.ID)
			if c.same {
				if got.Title != "The Film" || got.IDs.TVDB != 222 {
					t.Fatalf("the same special should take Plex's details: %+v", got)
				}
				return
			}
			if got.Title != "Episode 17" || !got.IDs.Empty() || got.PlexGUID != "" {
				t.Fatalf("the old special was taken over: %+v", got)
			}
			if info := e.EpisodeInfo(ctx, got); info.Plex.Key != "" {
				t.Fatalf("the old special's page shows the new one's details: %+v", info.Plex)
			}
			// A later import that knows the new one's id but no date finds it.
			again := model.Media{Kind: model.Episode, ShowTitle: "Haunted (2019)", Title: "The Film", Episode: 17, IDs: model.IDs{TVDB: 222}, ShowIDs: model.IDs{TVDB: 5}}
			if err := st.UpsertMedia(ctx, &again); err != nil || again.ID == old.ID || again.Title != "The Film" {
				t.Fatalf("%+v %v", again, err)
			}
			eps, err := e.ShowEpisodes(ctx, "Haunted (2019)", "")
			if err != nil || len(eps) != 2 || eps[0].Title == eps[1].Title || eps[0].Plays != 1 || eps[1].Plays != 1 {
				t.Fatalf("the show's page should list both: %+v %v", eps, err)
			}
		})
	}
}
