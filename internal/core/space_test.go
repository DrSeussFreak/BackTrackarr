package core

import (
	"context"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

func TestSpaceSaysWhatGrew(t *testing.T) {
	eng, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{DataDir: t.TempDir()})
	ctx := context.Background()
	if eng.Space(ctx) != nil {
		t.Fatal("a report before the first measurement")
	}
	day := time.Date(2027, 1, 1, 4, 0, 0, 0, time.Local)
	measure := func(at time.Time) *SpaceReport {
		t.Helper()
		if err := eng.trackSpace(ctx, at); err != nil {
			t.Fatal(err)
		}
		return eng.Space(ctx)
	}
	find := func(r *SpaceReport, name string) SpaceRow {
		for _, x := range r.Rows {
			if x.Name == name {
				return x
			}
		}
		t.Fatalf("no %q in %+v", name, r.Rows)
		return SpaceRow{}
	}
	if r := measure(day); r.Since != "" || find(r, "Plex titles").Change != 0 {
		t.Errorf("the first day: %+v", r)
	}
	const copies = "Earlier copies of Plex titles and playlists"
	for i := 0; i < 50; i++ {
		if _, err := st.DB.Exec(`INSERT INTO plex_versions(kind,ref_id,captured_at,hash,data) VALUES('item',?,1,'h',randomblob(20000))`, i); err != nil {
			t.Fatal(err)
		}
	}
	measure(day.Add(time.Hour)) // the same day again replaces the first
	if n := len(eng.spacePoints(ctx)); n != 1 {
		t.Errorf("%d measurements for one day", n)
	}
	if _, err := st.DB.Exec(`DELETE FROM plex_versions WHERE ref_id >= 25`); err != nil {
		t.Fatal(err)
	}
	r := measure(day.AddDate(0, 0, 1))
	c := find(r, copies)
	if r.Since != "2027-01-01" || c.Bytes < 500_000 || c.Bytes > 510_000 || c.Change > -500_000 {
		t.Errorf("%+v since %q", c, r.Since)
	}
	if e := find(r, "Empty, ready for new data"); e.Bytes < 400_000 {
		t.Errorf("empty space is %+v", e)
	}
	var total int64
	for i, x := range r.Rows {
		total += x.Bytes
		if i > 0 && x.Bytes > r.Rows[i-1].Bytes {
			t.Error("not biggest first")
		}
	}
	if err := st.TrimWAL(ctx); err != nil {
		t.Fatal(err)
	}
	if d, err := st.DBStats(ctx); err != nil || total < d.Size*9/10 || total > d.Size {
		t.Errorf("the parts add up to %d of %d, %v", total, d.Size, err)
	}
	for i := 2; i < 40; i++ {
		measure(day.AddDate(0, 0, i))
	}
	if n := len(eng.spacePoints(ctx)); n != spaceDays {
		t.Errorf("%d days kept", n)
	}
}
