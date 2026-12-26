package store

import (
	"context"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// Radarr wrote a film's name in capitals, so Continue watching showed it with
// no poster and a link to nothing.
func TestMoviesAreFoundWhateverTheCapitals(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	m := model.Media{Kind: model.Movie, Title: "The Quiet Mis-Step", Year: 2026, IDs: model.IDs{TMDB: 77}}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveItem(ctx, &PlexItem{ServerID: "srv", RatingKey: "900", SectionID: "1", SectionTitle: "Movies", Type: "movie", Title: "The Quiet Mis-Step", Year: 2026, Data: []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"The Quiet Mis-Step", "THE QUIET MIS-STEP"} {
		if got, ok := st.FindMovie(ctx, name, 2026); !ok || got.ID != m.ID {
			t.Errorf("FindMovie(%q) = %v %v", name, got.ID, ok)
		}
		if got, err := st.PlexMovies(ctx, name, 0); err != nil || len(got) != 1 || got[0].RatingKey != "900" {
			t.Errorf("PlexMovies(%q) = %+v %v", name, got, err)
		}
	}
	if _, ok := st.FindMovie(ctx, "THE QUIET MIS-STEP", 1990); ok {
		t.Error("another year is another film")
	}
	if got, ok := st.MovieByTMDB(ctx, 77); !ok || got.ID != m.ID {
		t.Errorf("MovieByTMDB = %v %v", got.ID, ok)
	}
}
