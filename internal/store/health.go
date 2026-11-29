package store

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

// DBStats is the size of the database and how much of it is empty space.
type DBStats struct {
	Size      int64 // the database file
	WAL       int64 // changes waiting to be folded into it
	Pages     int64
	FreePages int64
	PageSize  int64
	DiskFree  int64 // on the data volume; -1 when the system won't say
}

// Wasted is the space a compaction would give back.
func (d DBStats) Wasted() int64 { return d.FreePages * d.PageSize }

func (s *Store) DBStats(ctx context.Context) (DBStats, error) {
	var d DBStats
	for q, dst := range map[string]*int64{`PRAGMA page_count`: &d.Pages, `PRAGMA freelist_count`: &d.FreePages, `PRAGMA page_size`: &d.PageSize} {
		if err := s.DB.QueryRowContext(ctx, q).Scan(dst); err != nil {
			return d, err
		}
	}
	p := filepath.Join(s.dir, dbFileName)
	if info, err := os.Stat(p); err == nil {
		d.Size = info.Size()
	}
	if info, err := os.Stat(p + "-wal"); err == nil {
		d.WAL = info.Size()
	}
	d.DiskFree = diskFree(s.dir)
	return d, nil
}

// CheckLive runs SQLite's integrity check on the database in use: the quick
// one, or the thorough one that also compares every index.
func (s *Store) CheckLive(ctx context.Context, thorough bool) error {
	return checkDB(ctx, s.DB, thorough)
}

// Optimize refreshes the statistics SQLite plans queries with.
func (s *Store) Optimize(ctx context.Context) {
	_, _ = s.DB.ExecContext(ctx, `PRAGMA optimize`)
}

// TrimWAL folds waiting changes into the database and empties the log.
func (s *Store) TrimWAL(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	return err
}

// Compact rewrites the database without its empty space.
func (s *Store) Compact(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `VACUUM`)
	return err
}

// DropExpiredSessions removes sign-ins that have run out.
func (s *Store) DropExpiredSessions(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM auth_sessions WHERE expires_at < ?`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
