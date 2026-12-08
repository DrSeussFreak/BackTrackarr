package core

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

const recompressJob = "compress older backups"

// scheduleRecompress shrinks, once, the backups made before backups were
// compressed. It waits a few minutes after start so it doesn't compete with
// start-up work, and runs as a job, so it shows in the Jobs panel.
func (e *Engine) scheduleRecompress(ctx context.Context) {
	if len(e.st.OldUncompressedBackups()) == 0 {
		return
	}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Minute):
		}
		e.StartRecompress()
	}()
}

// StartRecompress starts the job that shrinks older backups. It reports
// false if there is nothing to do or the job is already running.
func (e *Engine) StartRecompress() bool {
	if len(e.st.OldUncompressedBackups()) == 0 {
		return false
	}
	return e.Jobs.Start(e.ctx, recompressJob, e.CompressOldBackups)
}

// CompressOldBackups rewrites each older backup in the compressed form, one at
// a time. A backup that can't be done is left exactly as it was.
func (e *Engine) CompressOldBackups(ctx context.Context, report func(string)) error {
	list := e.st.OldUncompressedBackups()
	var saved int64
	done, failed := 0, 0
	for i, p := range list {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		report(fmt.Sprintf("compressing %d of %d: %s", i+1, len(list), filepath.Base(p)))
		r, err := e.st.RecompressBackup(ctx, p)
		if err != nil {
			failed++
			e.log.Warn("an older backup wasn't compressed; it was kept as it was", "file", filepath.Base(p), "err", err)
			continue
		}
		done++
		saved += r.Before - r.After
		e.log.Info("compressed an older backup", "file", r.Name, "before", mb(r.Before), "after", mb(r.After))
	}
	msg := fmt.Sprintf("done: %d compressed, %s saved", done, mb(saved))
	if failed > 0 {
		msg += fmt.Sprintf("; %d left as they were (see the log)", failed)
	}
	report(msg)
	if done == 0 && failed > 0 {
		return fmt.Errorf("none of the %d older backups could be compressed", failed)
	}
	return nil
}
