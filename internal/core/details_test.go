package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestTitleDetailsComeFromPlexThenTMDB(t *testing.T) {
	ctx := context.Background()
	tmdbHits := 0
	tmdb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tmdbHits++
		switch {
		case r.URL.Path == "/3/movie/603":
			io.WriteString(w, `{"overview":"A hacker learns the truth.","runtime":136,"release_date":"1999-03-31","poster_path":"/abc123.jpg",
				"genres":[{"name":"Action"},{"name":"Science Fiction"}],"credits":{"cast":[{"name":"Keanu Reeves"},{"name":"Carrie-Anne Moss"}]}}`)
		case r.URL.Path == "/t/p/w342/abc123.jpg":
			w.Write(tinyPNG)
		case strings.HasPrefix(r.URL.Path, "/3/search/"):
			io.WriteString(w, `{"results":[]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer tmdb.Close()
	f := newFakePlex("srvA")
	cfg := &config.Config{TMDBKey: "k", TMDBURL: tmdb.URL, TMDBImageURL: tmdb.URL, DataDir: t.TempDir()}
	eng, st, _ := testEngine(t, f, cfg)
	st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_title,type,title,year,data,seen_at) VALUES('srvA','10','Movies','movie','Heat',1995,?,1)`,
		packForTest(t, `{"summary":"A crew of thieves.","duration":10200000,"originallyAvailableAt":"1995-12-15","contentRating":"R","thumb":"/library/metadata/10/thumb/1",
			"Genre":[{"tag":"Crime"},{"tag":"Drama"}],"Role":[{"tag":"Al Pacino"},{"tag":"Robert De Niro"}]}`))

	// In Plex: Plex's own details win. TMDB is asked once for links and cast
	// (here it doesn't know the title), and that answer is kept.
	heat := eng.MovieInfo(ctx, model.Media{Kind: model.Movie, Title: "Heat", Year: 1995})
	if heat.From != "Plex" || heat.Summary != "A crew of thieves." || heat.Minutes != 170 || heat.Rated != "R" || heat.Poster != "/art/plex/10" ||
		strings.Join(heat.Genres, ",") != "Crime,Drama" || strings.Join(heat.Cast, ",") != "Al Pacino,Robert De Niro" {
		t.Fatalf("Heat: %+v", heat)
	}
	eng.MovieInfo(ctx, model.Media{Kind: model.Movie, Title: "Heat", Year: 1995})
	if tmdbHits != 1 {
		t.Fatalf("TMDB should be asked once about a title Plex describes, got %d", tmdbHits)
	}
	// Not in Plex: TMDB, and only once a month.
	matrix := model.Media{Kind: model.Movie, Title: "The Matrix", Year: 1999, IDs: model.IDs{TMDB: 603}}
	info := eng.MovieInfo(ctx, matrix)
	if info.From != "TMDB" || info.Minutes != 136 || info.Poster != "/art/tmdb/abc123.jpg" || len(info.Cast) != 2 || info.Genres[1] != "Science Fiction" {
		t.Fatalf("Matrix: %+v", info)
	}
	eng.MovieInfo(ctx, matrix)
	if tmdbHits != 2 {
		t.Fatalf("details should be kept, TMDB was asked %d times", tmdbHits)
	}
	// Unknown everywhere: an empty answer, never an error.
	if x := eng.MovieInfo(ctx, model.Media{Kind: model.Movie, Title: "Nobody Knows This"}); !x.Empty() {
		t.Fatalf("unknown title: %+v", x)
	}

	// Pictures are fetched once, then read from disk.
	for i := 0; i < 2; i++ {
		b, typ, err := eng.Art(ctx, "plex", "10")
		if err != nil || typ != "image/png" || len(b) == 0 {
			t.Fatalf("plex poster: %v %s", err, typ)
		}
		if _, _, err := eng.Art(ctx, "tmdb", "abc123.jpg"); err != nil {
			t.Fatal(err)
		}
	}
	if f.thumbs != 1 || tmdbHits != 4 { // a search for Heat, details, a search for the unknown title, one picture
		t.Fatalf("posters should be cached: plex %d, tmdb %d", f.thumbs, tmdbHits)
	}
	if _, err := os.Stat(filepath.Join(cfg.DataDir, "art", "plex-10")); err != nil {
		t.Fatal("poster not kept on disk")
	}
	// Names that could reach other files or hosts are refused.
	for _, bad := range [][2]string{{"plex", "../10"}, {"plex", "10/../../x"}, {"tmdb", "../../etc/passwd"}, {"tmdb", "a b.jpg"}, {"other", "10"}} {
		if _, _, err := eng.Art(ctx, bad[0], bad[1]); err == nil {
			t.Fatalf("%v should be refused", bad)
		}
	}
}
