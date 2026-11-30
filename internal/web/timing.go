package web

import (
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
