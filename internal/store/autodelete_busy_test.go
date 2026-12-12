package store

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// Only a session still on screen holds a delete back. One that finished an
// hour ago must not, whatever the title's wait.
func TestBeingWatchedIgnoresFinishedSessions(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ep := model.Media{Kind: model.Episode, ShowTitle: "Jimmy Carr’s Am I The Asshole?", Season: 2, Episode: 6, Title: "Farting Fiancé",
		ShowIDs: model.IDs{TVDB: 464077, TMDB: 304159, IMDB: "tt37036468"}}
	if err := st.UpsertMedia(ctx, &ep); err != nil {
		t.Fatal(err)
	}
	r := DeleteRule{Kind: "series", Title: ep.ShowTitle, TVDB: 464077, TMDB: 304159, IMDB: "tt37036468"}
	set := func(state string, ago time.Duration) {
		t.Helper()
		if _, err := st.DB.ExecContext(ctx, `INSERT INTO sessions(key,media_id,user,state,progress,scrobbled,updated_at,player,source)
			VALUES('k',?,'DrSeussFreak',?,0.95,1,?,'TV','plex-webhook')
			ON CONFLICT(key) DO UPDATE SET state=excluded.state, updated_at=excluded.updated_at`, ep.ID, state, time.Now().Add(-ago).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		state string
		ago   time.Duration
		busy  bool
	}{
		{model.ActStop, time.Hour, false},
		{model.ActStop, time.Minute, false},
		{model.ActStart, 2 * time.Hour, true},
		{model.ActPause, 5 * time.Hour, true},
		{model.ActPause, 7 * time.Hour, false},
		{model.ActWatched, 10 * time.Minute, true},
		{model.ActWatched, time.Hour, false},
	} {
		set(c.state, c.ago)
		busy, err := st.BeingWatched(ctx, r)
		if err != nil || busy != c.busy {
			t.Errorf("%s %v ago: busy=%v, want %v (%v)", c.state, c.ago, busy, c.busy, err)
		}
		all, err := st.PlayingEpisodes(ctx)
		mine, err2 := st.PlayingForRule(ctx, r)
		if err != nil || err2 != nil || (len(all) == 1) != c.busy || (len(mine) == 1) != c.busy {
			t.Errorf("episodes playing, %s %v ago: %v %v, want busy=%v (%v %v)", c.state, c.ago, all, mine, c.busy, err, err2)
		}
	}
}
