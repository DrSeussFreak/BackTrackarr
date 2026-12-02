package web

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// steps times the parts of building a page. The result goes out as a
// Server-Timing header, which a browser's network tools show, so a slow page
// on a large library says which part was slow. It holds durations only.
type steps struct {
	last  time.Time
	parts []string
}

func newSteps() *steps { return &steps{last: time.Now()} }

// mark closes the step that just ran, under a short name.
func (t *steps) mark(name string) {
	now := time.Now()
	t.parts = append(t.parts, fmt.Sprintf("%s;dur=%d", name, now.Sub(t.last).Milliseconds()))
	t.last = now
}

func (t *steps) header(w http.ResponseWriter) {
	w.Header().Set("Server-Timing", strings.Join(t.parts, ", "))
}

// Warm works out, once at startup, the answers that take reading a long
// history: who has plays, where plays came from, and what the main person
// has watched. Without it the first visitor after a restart waits for them.
func (s *Server) Warm(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(10 * time.Second): // let startup work and the first requests go first
	}
	start := time.Now()
	users, _ := s.eng.VisibleUsers(ctx)
	_, _ = s.st.SourceCounts(ctx)
	if u := s.defaultUser(users); u != "" && ctx.Err() == nil {
		_, _ = s.st.SeenSetNow(ctx, u)
		_, _ = s.eng.UpNext(ctx, u) // the dashboard's Continue watching
	}
	_, _ = s.st.ImportExtraCounts(ctx)
	for _, kind := range []string{"", "game"} { // Books and Games totals
		if ctx.Err() == nil {
			_, _ = s.st.ShelfStats(ctx, kind)
		}
	}
	s.log.Info("slow answers ready", "took", time.Since(start).Round(time.Millisecond).String())
}

// dayText is a date for a short list: "today", "tomorrow", a weekday within
// the week, else the day and month.
func dayText(unix int64) string {
	t, now := time.Unix(unix, 0).Local(), time.Now()
	y, m, d := now.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	days := int(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Sub(today).Hours() / 24)
	switch {
	case days == 0:
		return "today"
	case days == 1:
		return "tomorrow"
	case days == -1:
		return "yesterday"
	case days > 1 && days < 7:
		return t.Format("Monday")
	}
	return t.Format("Jan 2")
}
