package web

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestHistoryPageNumbers(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	base := time.Now().Add(-1000 * time.Hour)
	for i := 0; i < 120; i++ {
		m := model.Media{Kind: model.Movie, Title: fmt.Sprintf("Film %03d", i), Year: 2000}
		st.UpsertMedia(ctx, &m)
		st.RecordPlay(ctx, m.ID, "sam", base.Add(time.Duration(i)*time.Hour), "test", "", false)
	}
	first := c.get("/history").Body.String()
	for _, want := range []string{"Page <b>1</b> of 3", "120 plays", "Older ›", "Last »", `name="page"`} {
		if !strings.Contains(first, want) {
			t.Errorf("page 1 should show %q", want)
		}
	}
	if strings.Contains(first, "« First") || strings.Contains(first, "‹ Newer") {
		t.Error("page 1 has no first or newer link")
	}
	// Jump to page 3: the oldest twenty, newest first.
	p3 := c.get("/history?page=3").Body.String()
	if !strings.Contains(p3, "Page <b>3</b> of 3") || !strings.Contains(p3, "Film 019") || strings.Contains(p3, "Film 020") || strings.Contains(p3, "Older ›") {
		t.Errorf("page 3 is the last twenty")
	}
	// Page 2 from its "newer" link lands where page 2 should.
	p2 := c.get("/history?page=2").Body.String()
	if !strings.Contains(p2, "Page <b>2</b> of 3") || !strings.Contains(p2, "Film 069") || strings.Contains(p2, "Film 070") || !strings.Contains(p2, "Film 020") {
		t.Errorf("page 2 should be films 069 to 020")
	}
	if p := c.get("/history?page=99").Body.String(); !strings.Contains(p, "Page <b>3</b> of 3") {
		t.Error("a page past the end opens the last one")
	}
}
