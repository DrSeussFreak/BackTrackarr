package core

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// differText names what the kept copies differ in most, by Plex's own names.
func differText(d map[string]int) string {
	names := slices.Collect(maps.Keys(d))
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(d[b]-d[a], strings.Compare(a, b)) })
	var out []string
	for _, n := range names[:min(len(names), 12)] {
		out = append(out, fmt.Sprintf("%s (%d)", n, d[n]))
	}
	if len(out) == 0 {
		return ""
	}
	return ". Titles kept differ most in: " + strings.Join(out, ", ")
}

const tidyJob = "remove duplicate Plex copies"

// StartTidyVersions removes the earlier versions of Plex titles and lists
// that hold nothing different, behind the page. False when it already runs.
func (e *Engine) StartTidyVersions() bool {
	for _, j := range e.Jobs.List() {
		if j.Name == tidyJob && j.State == JobRunning {
			return false
		}
	}
	e.Jobs.Start(e.ctx, tidyJob, func(ctx context.Context, report func(string)) error {
		r, err := e.st.TidyVersions(ctx, func(r store.TidyResult) {
			report(fmt.Sprintf("%d looked at, %d duplicates removed", r.Looked, r.Removed))
		})
		freed := ""
		if r.Removed > 0 {
			freed = " (" + mb(r.Bytes) + ")"
		}
		report(fmt.Sprintf("%d looked at, %d duplicates removed%s, %d different ones kept", r.Looked, r.Removed, freed, r.Looked-r.Removed) + differText(r.Differ))
		return err
	})
	return true
}
