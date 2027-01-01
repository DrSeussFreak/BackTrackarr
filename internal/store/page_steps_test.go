package store

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// Home's "Recently read" starts at the latest activity, the library page
// counts Sonarr's and Radarr's titles from an index, and For you reads only
// the ignored titles it shows. Each once opened every record it has.
func TestPageStepsReadOnlyWhatTheyShow(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	tx, err := st.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	do := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	raw := make([]byte, 9000)
	rand.New(rand.NewSource(1)).Read(raw)
	kinds := []string{"book", "audiobook", "game"}
	for i := 1; i <= 900; i++ {
		do(`INSERT INTO shelf_items(id,media_type,source,ext_key,title,norm_key,raw,first_seen,updated_at) VALUES(?,?,'csv',?,?,?,?,1,1)`,
			i, kinds[i%3], fmt.Sprint(i), fmt.Sprint("Title ", i), fmt.Sprint(i), raw)
		kind, at := "finish", 1000+i*7%901
		if i%10 == 0 {
			kind = "baseline"
		} else if i%11 == 0 {
			at = 0
		} else if i > 100 {
			at = 5000 // hundreds marked finished at once
		}
		do(`INSERT INTO shelf_events(item_id,kind,ext_id,at,source) VALUES(?,?,'x',?,'csv')`, i, kind, at)
		var gone any
		if i%9 == 0 {
			gone = 5
		}
		do(`INSERT INTO arr_items(instance,arr_id,kind,title,data,seen_at,deleted_at) VALUES(?,?,'movie',?,?,1,?)`,
			[]string{"radarr", "sonarr"}[i%2], i, fmt.Sprint("T", i), raw, gone)
		var reason any
		if i%4 == 0 {
			reason = "watched"
		}
		do(`INSERT INTO rec_ignores(user,kind,norm,title,created_at,reason) VALUES('sam','movie',?,?,?,?)`, fmt.Sprint("t", i), fmt.Sprint("T", i), i, reason)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	for _, kind := range []string{"", "book", "game", "all"} {
		got, err := st.RecentShelfEvents(ctx, kind, 10)
		if err != nil || len(got) != 10 {
			t.Fatalf("%q: %d rows, %v", kind, len(got), err)
		}
		in := shelfTypes(kind)
		if kind == "all" {
			in = `('book','audiobook','game')`
		}
		want, err := st.DB.Query(`SELECT e.id FROM shelf_events e JOIN shelf_items i ON i.id=e.item_id
			WHERE e.at>0 AND e.kind<>'baseline' AND i.media_type IN ` + in + ` ORDER BY e.at DESC, e.id DESC LIMIT 10`)
		if err != nil {
			t.Fatal(err)
		}
		for n := 0; want.Next(); n++ {
			var id int64
			if want.Scan(&id); got[n].ID != id {
				t.Errorf("%q: row %d is event %d, want %d", kind, n, got[n].ID, id)
			}
		}
		want.Close()
	}

	sum, err := st.ArchiveSummary(ctx)
	if err != nil || sum.ArrItems["radarr"] != 400 || sum.ArrItems["sonarr"] != 400 {
		t.Errorf("counts are %v, %v", sum.ArrItems, err)
	}
	var plan string
	rows, err := st.DB.Query("EXPLAIN QUERY PLAN " + arrCountsSQL)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a, b, c int
		var d string
		_ = rows.Scan(&a, &b, &c, &d)
		plan += d + "; "
	}
	rows.Close()
	if !strings.Contains(plan, "COVERING INDEX arr_items_list") {
		t.Errorf("counting opens the records: %s", plan)
	}

	latest, total, err := st.IgnoredLatest(ctx, "sam", 5)
	if err != nil || total != 675 || len(latest) != 5 || latest[0].Title != "T899" || latest[1].Title != "T898" || latest[3].Title != "T895" {
		t.Errorf("ignored: %d of %d, %v, %v", len(latest), total, latest, err)
	}
	if none, n, err := st.IgnoredLatest(ctx, "nobody", 5); len(none) != 0 || n != 0 || err != nil {
		t.Errorf("nobody ignored %v, %d, %v", none, n, err)
	}
	set, err := st.IgnoredSet(ctx, "sam")
	if err != nil || len(set) != 900 || !set["movie|t4"] {
		t.Errorf("the set holds %d, %v; watched ones belong in it", len(set), err)
	}
}

// A request made by a bare id can be named later.
func TestRenameRequest(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	id, err := st.AddRequest(ctx, Request{User: "sam", Kind: "title", Title: "tt0113277"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RenameRequest(ctx, id, "Heat (1995)", "tt0113277"); err != nil {
		t.Fatal(err)
	}
	r, err := st.GetRequest(ctx, id)
	if err != nil || r.Title != "Heat (1995)" || r.Detail != "tt0113277" || r.Status != "waiting" || time.Now().Unix()-r.CreatedAt > 60 {
		t.Errorf("%+v, %v", r, err)
	}
}
