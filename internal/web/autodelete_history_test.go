package web

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestAutoDeleteHistory(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.8")
	section := func(url string) string {
		t.Helper()
		_, page, ok := strings.Cut(c.get(url).Body.String(), `id="history"`)
		if !ok {
			t.Fatalf("%s: no history section", url)
		}
		page, _, _ = strings.Cut(page, "</section>")
		return page
	}
	has := func(page string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(page, w) {
				t.Errorf("history should contain %q:\n%s", w, page)
			}
		}
	}
	has(section("/autodelete"), "Nothing has been deleted yet.")

	ctx := context.Background()
	add := func(title, item, status string) {
		t.Helper()
		if err := st.LogDelete(ctx, store.DeleteLogRow{Instance: "sonarr", Title: title, Item: item, Users: "sam", Status: status}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 12; i++ {
		add("Ghosts", fmt.Sprintf("S06E%02d", i), "deleted")
	}
	add("Heat", "Heat", "deleted now")
	add("Scrubs", "S02E01", "failed")
	add("Scrubs", "S02E02", "skipped: the file changed since it was scheduled")

	first := section("/autodelete")
	has(first, "Showing 1 to 10 of 15.", "Deleted by hand", "Couldn't be deleted", "Not deleted: skipped: the file changed", "hoffset=10#history", "S06E12")
	if strings.Contains(first, "Newer") || strings.Contains(first, "S06E05") {
		t.Error("the first page holds only the ten newest")
	}
	last := section("/autodelete?hoffset=10")
	has(last, "Showing 11 to 15 of 15.", "Newer", "S06E01")
	if strings.Contains(last, "Older") {
		t.Error("the last page has nothing older")
	}
	has(section("/autodelete?hq=ghosts+s06e03"), "Showing 1 to 1 of 1.", "S06E03", "Clear filters")
	has(section("/autodelete?hresult=failed"), "Showing 1 to 2 of 2.", "Scrubs")
	has(section("/autodelete?hresult=deleted"), "of 13.", "hresult=deleted")
	has(section("/autodelete?hq=nothing"), "Nothing matches.", "Clear filters")
}
