package core

import (
	"context"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// People are found by either of their Plex names, and by a name combined
// here; a name that could be two people finds nobody.
func TestPlexPeopleByEitherName(t *testing.T) {
	ctx := context.Background()
	e, _, _ := testEngine(t, newFakePlex("srvA"), nil)
	c := func() *plex.Client { return plex.NewClient("http://localhost:1", "x") }
	users := []PlexUser{
		{Name: "owner1", Owner: true, Client: c()},
		{Name: "alice1987", ServerName: "Alice", Client: c()},
		{Name: "sam1", ServerName: "Sam", Client: c()},
		{Name: "sam2", ServerName: "Sam", Client: c()},
		{Name: "bob", ServerName: "owner1", Client: c()},
		{Name: "carol9", Client: c()},
	}
	if _, err := e.CombinePeople(ctx, "Carol", "carol9"); err != nil {
		t.Fatal(err)
	}
	by := e.plexByName(ctx, users)
	for name, want := range map[string]string{"alice": "alice1987", "alice1987": "alice1987", "carol": "carol9", "sam1": "sam1",
		"owner1": "owner1", "sam": "", "nobody": ""} {
		if got := by[name].Name; got != want {
			t.Errorf("%q is %q, want %q", name, got, want)
		}
	}
}
