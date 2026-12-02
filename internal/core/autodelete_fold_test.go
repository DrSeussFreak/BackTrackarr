package core

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The old shared wait becomes part of each title's own wait, once: a title at
// 0 hours with a shared 1 hour shows, and waits, 1 hour.
func TestSharedWaitFoldsIntoEachTitle(t *testing.T) {
	arr := &fakeArr{tags: "[]"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	ctx := context.Background()
	st.SaveDeleteRule(ctx, "sonarr", 5, []string{"Alex"}, true, 0)
	st.SaveDeleteRule(ctx, "radarr", 7, []string{"Alex"}, false, 3) // off, but keeps the same length if turned on
	zero := 0
	e.SetAutoDeleteOptions(ctx, DeleteOptions{DelayHours: 1, Tag: defaultDeleteTag, WaitHours: &zero})
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}, GraceHours: 0})

	for i := 0; i < 2; i++ { // twice: the second must change nothing
		if err := e.FoldSharedWait(ctx); err != nil {
			t.Fatal(err)
		}
	}
	got := map[string]int{}
	for _, inst := range []string{"sonarr", "radarr"} {
		rows, _ := st.CatalogTitles(ctx, storeFilter(inst))
		for _, r := range rows {
			got[r.Title] = r.GraceHours
		}
	}
	if got["Andor"] != 1 || got["Heat"] != 4 {
		t.Fatalf("each title's wait: %v", got)
	}
	o := e.AutoDeleteOptions(ctx)
	if o.DelayHours != 0 || o.NewWaitHours() != 1 {
		t.Fatalf("options after folding: %+v, new titles wait %d", o, o.NewWaitHours())
	}
	if d := e.DVRRules(ctx); d.GraceHours != 1 {
		t.Fatalf("DVR wait: %d", d.GraceHours)
	}
}

func storeFilter(instance string) store.TitleFilter { return store.TitleFilter{Instance: instance} }
