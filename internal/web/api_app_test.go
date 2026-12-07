package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// The apps read the same things the pages show, as JSON, and Mark as
// watched works the same way.
func TestAppAPI(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.3")
	var ep1 model.Media
	for i := 1; i <= 2; i++ {
		m := model.Media{Kind: model.Episode, ShowTitle: "Night Owls", Season: 1, Episode: i, Title: fmt.Sprintf("Part %d", i)}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			ep1 = m
			st.RecordPlay(ctx, m.ID, "sam", time.Unix(1700000000, 0), "plex-webhook", "TV", false)
		}
	}
	movie := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995, IDs: model.IDs{IMDB: "tt0113277"}}
	st.UpsertMedia(ctx, &movie)

	get := func(path string, out any) int {
		t.Helper()
		w := c.do("GET", path, nil, map[string]string{"Accept": "application/json"})
		if w.Code == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
				t.Fatalf("%s: %v\n%s", path, err, w.Body.String())
			}
		}
		return w.Code
	}

	var me struct {
		People  []apiPerson `json:"people"`
		Default string      `json:"default"`
	}
	if code := get("/api/me", &me); code != 200 || len(me.People) == 0 || me.People[0].Name != "sam" {
		t.Fatalf("me: %d %+v", code, me)
	}

	var show struct {
		Watched, Total int
		Seasons        []apiSeason `json:"seasons"`
		Info           apiInfo     `json:"info"`
	}
	if code := get("/api/show?user=sam&t="+url.QueryEscape("Night Owls"), &show); code != 200 || show.Watched != 1 || show.Total != 2 ||
		len(show.Seasons) != 1 || show.Info.Links == nil {
		t.Fatalf("show: %d %+v", code, show)
	}
	var season struct {
		Episodes []apiEpisode `json:"episodes"`
	}
	if code := get("/api/show?user=sam&s=1&t="+url.QueryEscape("Night Owls"), &season); code != 200 || len(season.Episodes) != 2 ||
		season.Episodes[0].Plays != 1 || season.Episodes[1].Plays != 0 || !season.Episodes[1].Aired {
		t.Fatalf("season: %d %+v", code, season)
	}
	if code := get("/api/show?t=Nope", &show); code != 404 {
		t.Fatalf("unknown show: %d", code)
	}

	var title struct {
		Media   model.Media `json:"media"`
		Plays   []any       `json:"plays"`
		Info    apiInfo     `json:"info"`
		CanMark bool        `json:"can_mark"`
	}
	if code := get(fmt.Sprintf("/api/title/%d?user=sam", movie.ID), &title); code != 200 || title.Media.Title != "Heat" || !title.CanMark ||
		len(title.Plays) != 0 || len(title.Info.Links) == 0 || title.Info.Links[0].Name != "IMDb" {
		t.Fatalf("title: %d %+v", code, title)
	}
	if code := get(fmt.Sprintf("/api/title/%d?user=sam", ep1.ID), &title); code != 200 || len(title.Plays) != 1 {
		t.Fatalf("episode: %d %+v", code, title)
	}

	q := url.Values{"kind": {"movie"}, "id": {fmt.Sprint(movie.ID)}, "user": {"sam"}, "when": {"now"}}
	var plan struct {
		Plan struct{ Here int } `json:"plan"`
	}
	if code := get("/api/mark/plan?"+q.Encode(), &plan); code != 200 || plan.Plan.Here != 1 {
		t.Fatalf("plan: %d %+v", code, plan)
	}
	if plays, _ := st.MediaPlays(ctx, movie.ID, "sam"); len(plays) != 0 {
		t.Fatal("the plan recorded a play")
	}
	w := c.form("/api/mark", q)
	var res struct {
		OK bool `json:"ok"`
	}
	if json.Unmarshal(w.Body.Bytes(), &res); w.Code != 200 || !res.OK {
		t.Fatalf("mark: %d %s", w.Code, w.Body.String())
	}
	if plays, _ := st.MediaPlays(ctx, movie.ID, "sam"); len(plays) != 1 {
		t.Fatalf("movie plays after marking: %d", len(plays))
	}

	var recs struct {
		Items []any `json:"items"`
	}
	if code := get("/api/recs", &recs); code != 200 || recs.Items == nil {
		t.Fatalf("recs: %d %+v", code, recs)
	}
}
