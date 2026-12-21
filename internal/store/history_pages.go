package store

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// Page numbers for History, which pages by a cursor (the last play shown)
// rather than by offset, so deep pages stay fast.

// historyFilter is the part of the History query that picks plays, without
// the cursor.
func historyFilter(q HistoryQuery) (string, []any) {
	var where []string
	var args []any
	if q.User != "" {
		where = append(where, `p.user = ?`)
		args = append(args, q.User)
	}
	if q.Kind != "" {
		where = append(where, `m.kind = ?`)
		args = append(args, q.Kind)
	}
	if q.Search != "" {
		like := "%" + q.Search + "%"
		where = append(where, `(m.title LIKE ? OR m.show_title LIKE ?)`)
		args = append(args, like, like)
	}
	if len(q.Hidden) > 0 {
		where = append(where, libraryShown)
		h := hiddenJSON(q.Hidden)
		args = append(args, h, h)
	}
	if len(where) == 0 {
		return "", nil
	}
	return ` WHERE ` + strings.Join(where, ` AND `), args
}

var historyCounts struct {
	mu  sync.Mutex
	of  *Store
	gen int64
	n   map[string]int
}

// HistoryCount is how many plays the filters match. It is kept until plays
// change: the same filters are asked for on every page.
func (s *Store) HistoryCount(ctx context.Context, q HistoryQuery) (int, error) {
	cond, args := historyFilter(q)
	key := fmt.Sprint(q.User, "\x00", q.Kind, "\x00", q.Search, "\x00", q.Hidden)
	gen := s.gen.Load()
	historyCounts.mu.Lock()
	if historyCounts.of != s || historyCounts.gen != gen {
		historyCounts.of, historyCounts.gen, historyCounts.n = s, gen, map[string]int{}
	}
	if n, ok := historyCounts.n[key]; ok {
		historyCounts.mu.Unlock()
		return n, nil
	}
	historyCounts.mu.Unlock()
	from := `plays p`
	if q.Kind != "" || q.Search != "" || len(q.Hidden) > 0 {
		from = `plays p JOIN media m ON m.id = p.media_id`
	}
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+from+cond, args...).Scan(&n); err != nil {
		return 0, err
	}
	historyCounts.mu.Lock()
	if historyCounts.of == s && historyCounts.gen == gen {
		historyCounts.n[key] = n
	}
	historyCounts.mu.Unlock()
	return n, nil
}

// HistoryNewer is how many matching plays come before the cursor: the
// position of the page that starts after it.
func (s *Store) HistoryNewer(ctx context.Context, q HistoryQuery) (int, error) {
	if q.BeforeTS == 0 {
		return 0, nil
	}
	cond, args := historyFilter(q)
	newer := `(p.watched_at > ? OR (p.watched_at = ? AND p.id >= ?))`
	if cond == "" {
		cond = ` WHERE ` + newer
	} else {
		cond += ` AND ` + newer
	}
	args = append(args, q.BeforeTS, q.BeforeTS, q.BeforeID)
	from := `plays p`
	if q.Kind != "" || q.Search != "" || len(q.Hidden) > 0 {
		from = `plays p JOIN media m ON m.id = p.media_id`
	}
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+from+cond, args...).Scan(&n)
	return n, err
}

// HistoryCursorAt is the cursor that starts a page after `skip` plays, or
// 0, 0 for the first page.
//
// It walks from whichever end is nearer: OFFSET reads every row it skips, so
// the last page of a long history, read from the newest play, would step
// over nearly all of them on every load.
func (s *Store) HistoryCursorAt(ctx context.Context, q HistoryQuery, skip int) (int64, int64, error) {
	if skip <= 0 {
		return 0, 0, nil
	}
	cond, args := historyFilter(q)
	from := `plays p`
	if q.Kind != "" || q.Search != "" || len(q.Hidden) > 0 {
		from = `plays p JOIN media m ON m.id = p.media_id`
	}
	order, offset := `DESC`, skip-1
	if total, err := s.HistoryCount(ctx, q); err == nil && skip <= total && total-skip < skip-1 {
		// The play at newest-first position skip-1 is at oldest-first
		// position total-skip.
		order, offset = `ASC`, total-skip
	}
	args = append(args, offset)
	var ts, id int64
	err := s.DB.QueryRowContext(ctx, `SELECT p.watched_at, p.id FROM `+from+cond+
		` ORDER BY p.watched_at `+order+`, p.id `+order+` LIMIT 1 OFFSET ?`, args...).Scan(&ts, &id)
	return ts, id, err
}
