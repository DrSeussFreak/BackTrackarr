package core

import (
	"context"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Chosen libraries can be read again here, which only reads Plex, or Plex
// can be asked to scan them, which is the one thing that reaches Plex.
func TestRefreshChosenLibraries(t *testing.T) {
	ctx := context.Background()
	f := newFakePlex("srvA")
	e, st, _ := testEngine(t, f, &config.Config{})
	libs, err := e.PlexLibraries(ctx)
	if err != nil || len(libs) != 1 || libs[0].Title != "Movies" {
		t.Fatalf("libraries: %+v %v", libs, err)
	}
	// Reading a library that isn't ticked reads nothing; the ticked one is read in full.
	said := ""
	if err := e.RereadLibraries(ctx, []string{"99"}, func(s string) { said = s }); err != nil || !strings.Contains(said, "0 items checked") {
		t.Fatalf("another library: %q %v", said, err)
	}
	if err := e.RereadLibraries(ctx, []string{"1"}, func(s string) { said = s }); err != nil || !strings.Contains(said, "2 items checked") {
		t.Fatalf("the ticked library: %q %v", said, err)
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM plex_items WHERE type='movie'`).Scan(&n)
	if n != 2 {
		t.Fatalf("both movies archived, got %d", n)
	}
	if err := e.RereadLibraries(ctx, nil, func(string) {}); err == nil {
		t.Fatal("nothing chosen should be refused")
	}
	if len(f.scans) != 0 || len(f.writes) != 0 {
		t.Fatalf("reading must not make Plex do anything: %v %v", f.scans, f.writes)
	}
	// Scanning asks Plex once per chosen library, and only for real ones.
	asked, err := e.ScanLibraries(ctx, []string{"1", "99"})
	if err != nil || len(asked) != 1 || asked[0] != "Movies" || len(f.scans) != 1 || f.scans[0] != "/library/sections/1/refresh" {
		t.Fatalf("scan: %v %v %v", asked, err, f.scans)
	}
	if _, err := e.ScanLibraries(ctx, []string{"99"}); err == nil {
		t.Fatal("no real library chosen should be refused")
	}
	if len(f.writes) != 0 {
		t.Fatalf("a scan changes nothing else: %v", f.writes)
	}
}
