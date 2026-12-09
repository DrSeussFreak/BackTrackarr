package web

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

var catalogTitle = regexp.MustCompile(`class="tick"[^>]*> <b>([^<]+)</b>`)

// titlesOn lists the catalog's titles in the order a page shows them.
func titlesOn(page string) string {
	var out []string
	for _, m := range catalogTitle.FindAllStringSubmatch(page, -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, ",")
}

func TestAutoDeleteCatalogFiltersSortsAndSuggests(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	for _, it := range []store.ArrItem{
		{Instance: "sonarr", ArrID: 1, Kind: "series", Title: "Andor", Year: 2022, TVDB: 1, Data: []byte(`{}`)},
		{Instance: "sonarr", ArrID: 2, Kind: "series", Title: "The Bear", Year: 2022, TVDB: 2, Data: []byte(`{}`)},
		{Instance: "sonarr", ArrID: 3, Kind: "series", Title: "100% Wolf", Year: 2020, TVDB: 3, Data: []byte(`{}`)},
		{Instance: "radarr", ArrID: 4, Kind: "movie", Title: "Heat", Year: 1995, TMDB: 4, Data: []byte(`{}`)},
		{Instance: "radarr", ArrID: 5, Kind: "movie", Title: "Bear Country", Year: 1953, TMDB: 5, Data: []byte(`{}`)},
		{Instance: "radarr", ArrID: 6, Kind: "movie", Title: "Zodiac", TMDB: 6, Data: []byte(`{}`)},
	} {
		if _, err := st.SaveArrItem(ctx, it); err != nil {
			t.Fatal(err)
		}
	}
	st.SaveDeleteRule(ctx, "sonarr", 2, []string{"Sam", "Alex"}, true, 420)
	st.SaveDeleteRule(ctx, "radarr", 4, []string{"Alex"}, true, 120)
	st.SaveDeleteRule(ctx, "radarr", 6, []string{"Sam"}, false, 1800) // has people, but not ticked

	for _, tc := range []struct{ query, want string }{
		{"", "100% Wolf,Andor,Bear Country,Heat,The Bear,Zodiac"},
		{"?sort=name-z", "Zodiac,The Bear,Heat,Bear Country,Andor,100% Wolf"},
		{"?sort=newest", "Andor,The Bear,100% Wolf,Heat,Bear Country,Zodiac"},
		{"?sort=oldest", "Bear Country,Heat,100% Wolf,Andor,The Bear,Zodiac"}, // no year goes last
		{"?sort=ticked", "Heat,The Bear,100% Wolf,Andor,Bear Country,Zodiac"},
		{"?sort=wait", "The Bear,Heat,100% Wolf,Andor,Bear Country,Zodiac"},
		{"?sort=source", "Bear Country,Heat,Zodiac,100% Wolf,Andor,The Bear"},
		{"?sort=nonsense", "100% Wolf,Andor,Bear Country,Heat,The Bear,Zodiac"},
		{"?state=on", "Heat,The Bear"},
		{"?on=1", "Heat,The Bear"}, // links saved before the state filter
		{"?state=off", "100% Wolf,Andor,Bear Country,Zodiac"},
		{"?person=sam", "The Bear,Zodiac"},
		{"?person=Alex&state=on&sort=name-z", "The Bear,Heat"},
		{"?q=bear&sort=newest", "The Bear,Bear Country"},
		{"?q=100%25", "100% Wolf"}, // % is text, not a wildcard
		{"?q=_", ""},
		{"?kind=movie&state=off&sort=oldest", "Bear Country,Zodiac"},
	} {
		if got := titlesOn(c.get("/autodelete" + tc.query).Body.String()); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.query, got, tc.want)
		}
	}

	page := c.get("/autodelete?q=bear&state=on&person=Sam&sort=newest&kind=series").Body.String()
	for _, want := range []string{`id="catalog-q" value="bear"`, `<option value="on" selected>`, `<option value="Sam" selected>`, `<option value="newest" selected>`,
		"Clear filters", `name="return" value="?kind=series&amp;person=Sam&amp;q=bear&amp;sort=newest&amp;state=on"`, "Showing 1 to 1 of 1"} {
		if !strings.Contains(page, want) {
			t.Errorf("filtered page should contain %q", want)
		}
	}
	if p := c.get("/autodelete?q=nothing-like-this").Body.String(); !strings.Contains(p, "Nothing matches.") || !strings.Contains(p, "autodelete.") || !strings.Contains(p, `id="catalog-q"`) {
		t.Error("an empty result should keep the search box and its script")
	}

	suggest := func(query string) string {
		t.Helper()
		w := c.get("/autodelete/suggest" + query)
		var res struct {
			Titles []store.TitleHint `json:"titles"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil {
			t.Fatalf("suggest %s: %d %s", query, w.Code, w.Body.String())
		}
		var out []string
		for _, h := range res.Titles {
			out = append(out, h.Title+"/"+h.Kind+"/"+h.Instance)
		}
		return strings.Join(out, ",")
	}
	for _, tc := range []struct{ query, want string }{
		{"?q=bea", "Bear Country/movie/radarr,The Bear/series/sonarr"}, // starts with it first
		{"?q=BEA&kind=series", "The Bear/series/sonarr"},
		{"?q=a&instance=radarr", "Bear Country/movie/radarr,Heat/movie/radarr,Zodiac/movie/radarr"},
		{"?q=%25", "100% Wolf/series/sonarr"},
		{"?q=", ""},
		{"?q=zzz", ""},
	} {
		if got := suggest(tc.query); got != tc.want {
			t.Errorf("suggest %q: got %q, want %q", tc.query, got, tc.want)
		}
	}
}
