package web

import "testing"

// Names shown without their own record still link somewhere useful.
func TestTitleLinkHelpers(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{kindURL("show", "Bad Monkey", 2023), "/show?t=Bad+Monkey"},
		{kindURL("episode", "Scrubs (2026)", 0), "/show?t=Scrubs+%282026%29"},
		{kindURL("movie", "Beetlejuice", 1988), "/find?kind=movie&title=Beetlejuice&year=1988"},
		{kindURL("movie", "Dune", 0), "/find?kind=movie&title=Dune"},
		{rankURL("Best Medicine · S02E03"), "/show?t=Best+Medicine&s=2"},
		{rankURL("Heat"), "/find?kind=movie&title=Heat"},
	} {
		if c.got != c.want {
			t.Errorf("got %s, want %s", c.got, c.want)
		}
	}
}
