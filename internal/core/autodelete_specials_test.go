package core

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// Keep the newest goes by when an episode aired, and specials count.
func TestAutoDeleteKeepsNewSpecials(t *testing.T) {
	ctx := context.Background()
	type ep struct {
		s, n int
		air  string
	}
	for _, c := range []struct {
		name string
		eps  []ep
		keep int
		want string // what goes
	}{
		{"a new special stays", []ep{{1, 1, "2026-01-01"}, {1, 2, "2026-01-08"}, {0, 27, "2026-12-24"}}, 2, "S01E01"},
		{"an old special goes first", []ep{{0, 1, "2020-01-01"}, {1, 1, "2026-01-01"}, {1, 2, "2026-01-08"}}, 2, "S00E01"},
		{"a special with no date isn't counted", []ep{{0, 3, ""}, {1, 1, "2026-01-01"}, {1, 2, "2026-01-08"}}, 2, "S00E03"},
		{"a regular episode with no date follows the one before it", []ep{{1, 1, "2026-01-01"}, {1, 2, "2026-01-08"}, {1, 3, ""}, {0, 1, "2025-01-01"}}, 2, "S00E01,S01E01"},
		{"no dates at all: by number", []ep{{1, 1, ""}, {2, 1, ""}, {1, 9, ""}}, 1, "S01E01,S01E09"},
		{"0 keeps none", []ep{{0, 1, "2026-12-24"}}, 0, "S00E01"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var list []string
			arr := &fakeArr{tags: "[]"}
			srv := httptest.NewServer(arr)
			defer srv.Close()
			e, st := deleteEngine(t, srv.URL)
			for i, x := range c.eps {
				air := ""
				if x.air != "" {
					air = `,"airDateUtc":"` + x.air + `T20:00:00Z"`
				}
				list = append(list, fmt.Sprintf(`{"id":%d,"seasonNumber":%d,"episodeNumber":%d,"episodeFileId":%d,"hasFile":true%s}`, i+1, x.s, x.n, 100+i, air))
				m := model.Media{Kind: model.Episode, Title: fmt.Sprintf("T%d-%d", x.s, x.n), ShowTitle: "Andor", Season: x.s, Episode: x.n, ShowIDs: model.IDs{TVDB: 393189}}
				if err := st.UpsertMedia(ctx, &m); err != nil {
					t.Fatal(err)
				}
				st.RecordPlay(ctx, m.ID, "Alex", time.Now().Add(-72*time.Hour), "test", "", false)
			}
			arr.eps = "[" + strings.Join(list, ",") + "]"
			st.SetDeleteKeepLast(ctx, "sonarr", 5, c.keep)
			st.SaveDeleteRule(ctx, "sonarr", 5, []string{"Alex"}, true, 0)
			p, err := e.PreviewDeletes(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range p.Ready {
				got = append(got, r.Item)
			}
			if s := strings.Join(sorted(got), ","); s != c.want {
				t.Errorf("would delete %q, want %q", s, c.want)
			}
			if len(p.Newest) != min(c.keep, len(c.eps)) {
				t.Errorf("kept as newest: %+v", p.Newest)
			}
			// What Frontarr shows as waiting is the same, before the wait ends.
			st.SaveDeleteRule(ctx, "sonarr", 5, []string{"Alex"}, true, 100*60)
			rule, _ := st.DeleteRuleOf(ctx, "sonarr", 5)
			w, err := e.TitleWaiting(ctx, rule)
			if err != nil {
				t.Fatal(err)
			}
			got = nil
			for _, r := range w {
				got = append(got, r.Item)
			}
			if s := strings.Join(sorted(got), ","); s != c.want {
				t.Errorf("waiting %q, want %q", s, c.want)
			}
		})
	}
}
