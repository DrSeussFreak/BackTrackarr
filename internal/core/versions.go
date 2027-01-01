package core

import (
	"context"
	"fmt"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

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
		report(fmt.Sprintf("%d looked at, %d duplicates removed (%s), %d different ones kept", r.Looked, r.Removed, mb(r.Bytes), r.Looked-r.Removed))
		return err
	})
	return true
}
