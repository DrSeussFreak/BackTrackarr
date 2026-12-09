package store

import (
	"context"
	"testing"
	"time"
)

// A second person's first visit during someone else's rebuild waits in line
// instead of being dropped, and WarmStats builds and saves totals at once.
func TestStatsRebuildQueuesEachPerson(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	for i, user := range []string{"a", "b", "c"} {
		if _, err := st.DB.Exec(`INSERT INTO media(id,kind,title,updated_at) VALUES(?,'movie','Film',1)`, i+1); err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB.Exec(`INSERT INTO plays(media_id,user,watched_at,source) VALUES(?,?,1700000000,'t')`, i+1, user); err != nil {
			t.Fatal(err)
		}
	}
	st.gen.Add(1)
	st.statsCost.Store(int64(statsBudget)) // too big to build in a request
	for _, user := range []string{"a", "b"} {
		if _, updating := st.StatsNow(ctx, user); !updating {
			t.Fatalf("%s: should be building behind the page", user)
		}
	}
	for end := time.Now().Add(10 * time.Second); st.statsBusy.Load(); {
		if time.Now().After(end) {
			t.Fatal("background rebuild never finished")
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, user := range []string{"a", "b"} {
		if v, _ := st.GetKV(ctx, statsSavedKey+user); v == "" {
			t.Errorf("%s: never rebuilt", user)
		}
	}
	if err := st.WarmStats(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	st.statsCost.Store(int64(statsBudget))
	if got, updating := st.StatsNow(ctx, "c"); updating || got.Plays != 1 {
		t.Fatalf("c after warming: plays=%d updating=%v", got.Plays, updating)
	}
}
