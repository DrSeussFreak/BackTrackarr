package web

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

type reportAnswer struct {
	From, To, User string
	Everyone       bool
	People         []string
	Report         store.Report
	StorageReady   bool
}

func reportAs(t *testing.T, c *client, q string) reportAnswer {
	t.Helper()
	w := c.do(http.MethodGet, "/api/reports?"+q, nil, map[string]string{"Accept": "application/json"})
	var out reportAnswer
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("/api/reports?%s: %d %s", q, w.Code, w.Body.String())
	}
	return out
}

// TestReportsOwnOnly: the owner sees everyone and may pick a person; a
// member gets their own plays whoever they ask for, and nothing from a Plex
// library hidden from them.
func TestReportsOwnOnly(t *testing.T) {
	_, h, st := newPermServer(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO plex_items (server_id, rating_key, section_id, section_title, type, guid, title, year, seen_at, added_at) VALUES
			('srv','1','1','Films','movie','plex://movie/open','Open Film',2020,1,1765000000),
			('srv','2','2','Kids','movie','plex://movie/z','Zanzibar Film',2021,1,1765000000)`,
		`INSERT INTO media (id, kind, title, year, plex_guid, duration_s, updated_at) VALUES
			(1,'movie','Open Film',2020,'plex://movie/open',3600,1),(2,'movie','Zanzibar Film',2021,'plex://movie/z',3600,1)`,
		`INSERT INTO plays (media_id, user, watched_at, source) VALUES
			(1,'kim',1765000000,'t'),(2,'kim',1765000100,'t'),(1,'bob',1765000200,'t'),(2,'bob',1765000300,'t')`,
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.PlexUser = "kim"
	a.Denies = []string{"plexlib:2"}
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	kim := signIn(t, h, "10.9.6.2", "kim", "kim-password-1")
	owner := signIn(t, h, "10.9.6.3", "admin", "s3cret-owner")
	const dates = "from=2025-12-01&to=2025-12-31"

	all := reportAs(t, owner, dates)
	if all.Report.Plays != 4 || !all.Everyone || len(all.People) != 2 || len(all.Report.Libraries) != 2 || all.From != "2025-12-01" {
		t.Errorf("owner, everyone: %+v", all)
	}
	if one := reportAs(t, owner, dates+"&user=bob"); one.Report.Plays != 2 || len(one.Report.People) != 1 {
		t.Errorf("owner, bob: %+v", one.Report)
	}
	for _, q := range []string{dates, dates + "&user=bob", dates + "&user="} {
		mine := reportAs(t, kim, q)
		r := mine.Report
		if r.Plays != 1 || len(r.People) != 1 || r.People[0].Name != "kim" || mine.Everyone || len(mine.People) != 0 {
			t.Errorf("kim asking %q: plays %d people %+v picker %v", q, r.Plays, r.People, mine.People)
		}
		if len(r.Libraries) != 1 || r.Libraries[0].Name != "Films" || len(r.Top) != 1 || r.Added.Movies != 1 {
			t.Errorf("kim asking %q sees a hidden library: %+v %+v %+v", q, r.Libraries, r.Top, r.Added)
		}
	}
	// Dates that make no sense: the last 30 days, not an error.
	if w := owner.do(http.MethodGet, "/api/reports?from=tomorrow&to=x", nil, nil); w.Code != http.StatusOK {
		t.Errorf("bad dates: %d", w.Code)
	}
}

func TestStreamMode(t *testing.T) {
	for want, md := range map[string]plex.Metadata{
		store.StreamDirect:    {},
		store.StreamRepack:    {TranscodeSession: &plex.TranscodeInfo{VideoDecision: "copy", AudioDecision: "copy"}},
		store.StreamConverted: {TranscodeSession: &plex.TranscodeInfo{VideoDecision: "copy", AudioDecision: "transcode"}},
	} {
		if got := core.StreamMode(&md); got != want {
			t.Errorf("%+v: %s, want %s", md.TranscodeSession, got, want)
		}
	}
}
