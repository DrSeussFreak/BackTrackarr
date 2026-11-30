package store

import (
	"context"
	"testing"
)

func TestImportExtraCountsFollowNewRecords(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	count := func() int64 {
		t.Helper()
		rows, err := st.ImportExtraCounts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var n int64
		for _, r := range rows {
			n += r.Count
		}
		return n
	}
	if count() != 0 {
		t.Fatal("nothing kept yet")
	}
	st.SaveImportExtra(ctx, "trakt", "watchlist", "Heat", []byte(`{"a":1}`))
	st.SaveImportExtra(ctx, "trakt", "watchlist", "Ronin", []byte(`{"a":2}`))
	if count() != 2 {
		t.Fatal("the held answer must be dropped when a record is kept")
	}
	st.SaveImportExtra(ctx, "trakt", "watchlist", "Heat", []byte(`{"a":1}`)) // the same record again
	if count() != 2 {
		t.Fatal("a repeat is not a new record")
	}
}
