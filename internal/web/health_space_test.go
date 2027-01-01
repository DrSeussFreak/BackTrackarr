package web

import (
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

func TestSpaceRows(t *testing.T) {
	got := spaceRows(&core.SpaceReport{Since: "2027-01-01", Rows: []core.SpaceRow{
		{Name: "Grew", Bytes: 30 << 20, Change: 5 << 20},
		{Name: "Shrank", Bytes: 20 << 20, Change: -2 << 20},
		{Name: "Same", Bytes: 10 << 20, Change: 900},
		{Name: "Emptied", Bytes: 0, Change: -8 << 20},
		{Name: "Nothing", Bytes: 50, Change: 50},
	}})
	want := []spaceRow{{"Grew", "30.0 MB", "+5.0 MB"}, {"Shrank", "20.0 MB", "−2.0 MB"}, {"Same", "10.0 MB", ""}, {"Emptied", "1 KB", "−8.0 MB"}}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%+v, want %+v", got[i], want[i])
		}
	}
}
