package core

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

const newSpecial = `{"event":"%s","user":true,"owner":true,"Account":{"title":"Me"},"Player":{"title":"TV","uuid":"u"},
	"Metadata":{"type":"episode","ratingKey":"900","guid":"plex://episode/new","grandparentTitle":"Haunted (2019)","grandparentRatingKey":"800","title":"The Film","year":2026,
	"parentIndex":0,"index":17,"duration":6000000,"viewOffset":%d%s}}`

// A new special can take the number an older one had. It is its own episode,
// not another play of the old one.
func TestSpecialThatTookAnOldNumber(t *testing.T) {
	for name, guids := range map[string]string{"ids in the webhook": `,"Guid":[{"id":"tvdb://222"},{"id":"tmdb://22"}]`, "ids from Plex": ""} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newFakePlex("m1")
			f.add(map[string]any{"ratingKey": "900", "type": "episode", "guid": "plex://episode/new", "title": "The Film", "grandparentTitle": "Haunted (2019)",
				"grandparentRatingKey": "800", "parentIndex": 0, "index": 17, "year": 2026, "duration": 6000000, "Guid": []any{map[string]any{"id": "tvdb://222"}, map[string]any{"id": "tmdb://22"}}})
			f.add(map[string]any{"ratingKey": "800", "type": "show", "title": "Haunted (2019)", "guid": "plex://show/h", "Guid": []any{map[string]any{"id": "tvdb://5"}}})
			e, st, _ := testEngine(t, f, nil)
			old := model.Media{Kind: model.Episode, ShowTitle: "Haunted", Title: "Episode 17", Year: 2019, Season: 0, Episode: 17,
				IDs: model.IDs{TVDB: 111, TMDB: 11}, ShowIDs: model.IDs{TVDB: 5}}
			if err := st.UpsertMedia(ctx, &old); err != nil {
				t.Fatal(err)
			}
			st.RecordPlay(ctx, old.ID, "Me", time.Now().AddDate(-4, 0, 0), "simkl-import", "", false)
			hook := func(event string, at int) {
				t.Helper()
				if err := e.HandlePlexWebhook(ctx, []byte(fmt.Sprintf(newSpecial, event, at, guids))); err != nil {
					t.Fatal(err)
				}
			}
			hook("media.play", 0)
			now, err := st.NowPlaying(ctx)
			if err != nil || len(now) != 1 || now[0].Media.Title != "The Film" || now[0].Media.Year != 2026 || now[0].Media.IDs.TVDB != 222 {
				t.Fatalf("now playing: %+v %v", now, err)
			}
			hook("media.scrobble", 5700000)
			if p, _ := st.MediaPlays(ctx, old.ID, ""); len(p) != 1 {
				t.Errorf("the old special has %d plays", len(p))
			}
			if p, _ := st.MediaPlays(ctx, now[0].Media.ID, ""); len(p) != 1 {
				t.Errorf("the new special has %d plays", len(p))
			}
		})
	}
}

// A special taken for an older one before this was fixed lets go of it the
// next time it plays, and joins what an import recorded under its own name.
func TestSpecialTakenForAnotherLetsGo(t *testing.T) {
	ctx := context.Background()
	e, st, _ := testEngine(t, newFakePlex("m1"), nil)
	old := model.Media{Kind: model.Episode, ShowTitle: "Haunted", Title: "Episode 17", Season: 0, Episode: 17, IDs: model.IDs{TVDB: 111}, ShowIDs: model.IDs{TVDB: 5}, PlexGUID: "plex://episode/new", PlexKey: "900"}
	imported := model.Media{Kind: model.Episode, ShowTitle: "Haunted (2019)", Title: "The Film", Season: 0, Episode: 17}
	for _, m := range []*model.Media{&old, &imported} {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	hook := func() {
		if err := e.HandlePlexWebhook(ctx, []byte(fmt.Sprintf(newSpecial, "media.play", 0, `,"Guid":[{"id":"tvdb://222"}]`))); err != nil {
			t.Fatal(err)
		}
	}
	hook()
	hook()
	now, _ := st.NowPlaying(ctx)
	if len(now) != 1 || now[0].Media.ID == old.ID || now[0].Media.IDs.TVDB != 222 {
		t.Fatalf("now playing: %+v", now)
	}
	t.Logf("imported %d, playing %d", imported.ID, now[0].Media.ID)
	if now[0].Media.ID != imported.ID {
		t.Error("a second copy was made")
	}
	if m, _ := st.GetMedia(ctx, old.ID); m.PlexGUID != "" {
		t.Error("the old special still holds the new one's Plex id")
	}
}

// Two specials with one number are two lines on the show's page, and an
// episode an import only numbered takes its name from Plex.
func TestSpecialsShareANumberOnThePage(t *testing.T) {
	ctx := context.Background()
	e, st, _ := testEngine(t, newFakePlex("m1"), nil)
	show := model.IDs{TVDB: 5}
	for i, id := range []int{111, 222} {
		m := model.Media{Kind: model.Episode, ShowTitle: "Haunted", Title: fmt.Sprint("Special ", i), Season: 0, Episode: 17, IDs: model.IDs{TVDB: id}, ShowIDs: show}
		st.UpsertMedia(ctx, &m)
		st.RecordPlay(ctx, m.ID, "Me", time.Now().Add(-time.Hour), "test", "", false)
	}
	if eps, _ := e.ShowEpisodes(ctx, "Haunted", ""); len(eps) != 2 || eps[0].Plays != 1 || eps[1].Plays != 1 {
		t.Errorf("%+v", eps)
	}
	a := model.Media{Kind: model.Episode, ShowTitle: "Haunted", Title: "Episode 4", Year: 2019, Season: 1, Episode: 4, IDs: model.IDs{TVDB: 9}, ShowIDs: show}
	st.UpsertMedia(ctx, &a)
	b := model.Media{Kind: model.Episode, ShowTitle: "Haunted", Title: "Free Pass", Year: 2020, Season: 1, Episode: 4, ShowIDs: show, PlexGUID: "plex://episode/4"}
	st.UpsertMedia(ctx, &b)
	if b.ID != a.ID || b.Title != "Free Pass" || b.Year != 2020 {
		t.Errorf("%+v", b)
	}
	// Auto-delete: the old special's play says nothing about the new file.
	r := store.DeleteRule{Kind: "series", TVDB: 5}
	w, err := st.EpisodeWatches(ctx, r, map[int]store.Special{17: {TVDB: 333}})
	if err != nil || len(w[[2]int{0, 17}]) != 0 {
		t.Errorf("%v %v", w, err)
	}
	if w, _ = st.EpisodeWatches(ctx, r, map[int]store.Special{17: {TVDB: 222}}); len(w[[2]int{0, 17}]) != 1 {
		t.Errorf("%v", w)
	}
}
