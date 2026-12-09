package core

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// A job that found the database busy (another writer held it past every
// wait) is tried once more instead of failing.
func TestJobRetriesOnceWhenDatabaseBusy(t *testing.T) {
	old := jobBusyRetry
	jobBusyRetry = 10 * time.Millisecond
	defer func() { jobBusyRetry = old }()
	j := &Jobs{m: map[string]*job{}}
	var runs atomic.Int32
	j.Start(context.Background(), "busy once", func(context.Context, func(string)) error {
		if runs.Add(1) == 1 {
			return sqlite3.BUSY
		}
		return nil
	})
	j.Start(context.Background(), "busy always", func(context.Context, func(string)) error { return sqlite3.BUSY })
	j.Wait(5 * time.Second)
	states := map[string]string{}
	for _, x := range j.List() {
		states[x.Name] = x.State
	}
	if runs.Load() != 2 || states["busy once"] != JobDone || states["busy always"] != JobFailed {
		t.Fatalf("runs %d, states %v", runs.Load(), states)
	}
}
