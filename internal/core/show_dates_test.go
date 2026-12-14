package core

import (
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestShowDatesOrder(t *testing.T) {
	d := &showDates{
		plex:     map[[2]int]string{{1, 1}: "1990-01-05"},
		byNum:    map[[2]int]string{{1, 1}: "1999-09-09", {1, 2}: "1990-02-02", {9, 9}: "2003-03-03"},
		byTitle:  map[string]string{store.NormTitle("Stocks Down, Sex Up"): "2001-07-07"},
		premiere: "1990-04-21",
	}
	day := func(t time.Time) string { return t.Format("2006-01-02") }
	for _, c := range []struct {
		s, e  int
		title string
		year  int
		want  string
		exact bool
	}{
		{1, 1, "", 0, "1990-01-05", true},                         // Plex's own date first
		{1, 33, "Real Sex 33: Stocks Down, Sex Up", 0, "", false}, // a title only matches exactly
		{1, 33, "Stocks Down, Sex Up", 0, "2001-07-07", true},     // TMDB by title
		{1, 2, "Episode 2", 0, "1990-02-02", true},                // TMDB by number
		{5, 5, "", 1995, "1995-01-01", false},                     // the episode's year
		{5, 5, "", 0, "1990-04-21", false},                        // the show's first day
	} {
		got, exact := d.at(c.s, c.e, c.title, c.year)
		want := c.want
		if want == "" {
			want = "1990-04-21" // nothing matched: the show's first day
		}
		if day(got) != want || exact != c.exact {
			t.Errorf("S%dE%d %q: got %s %v, want %s %v", c.s, c.e, c.title, day(got), exact, want, c.exact)
		}
	}
	if got, _ := (&showDates{}).at(1, 1, "", 0); !got.IsZero() {
		t.Fatalf("nothing known should give no date, got %v", got)
	}
}
