package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
)

// Combining two names for one person. Plex gives everyone two: the name the
// server knows them by, which comes with plays from Plex itself, and their
// plex.tv username, which Tautulli and imports use. The same watch then shows
// up twice, once under each.

const aliasKey = "people|aliases" // {"gwenfederman": "Gwen"}: plays under the first are recorded as the second

var aliasCache struct {
	mu  sync.Mutex
	of  *Store
	ok  bool
	set map[string]string
}

// Aliases maps a combined name, in lower case, to the name it was combined into.
func (s *Store) Aliases(ctx context.Context) map[string]string {
	aliasCache.mu.Lock()
	defer aliasCache.mu.Unlock()
	if aliasCache.of == s && aliasCache.ok {
		return aliasCache.set
	}
	set := map[string]string{}
	if v, _ := s.GetKV(ctx, aliasKey); v != "" {
		_ = json.Unmarshal([]byte(v), &set)
	}
	aliasCache.of, aliasCache.ok, aliasCache.set = s, true, set
	return set
}

// canonical is the name a play or rating is kept under.
func (s *Store) canonical(ctx context.Context, user string) string {
	if to := s.Aliases(ctx)[strings.ToLower(user)]; to != "" {
		return to
	}
	return user
}

// DropNamelessDuplicates removes plays recorded with no name that are the
// same watch as someone's named play (the same title within three hours).
// Plex "Mark as watched" scans recorded managed users' watches that way.
func (s *Store) DropNamelessDuplicates(ctx context.Context) (int64, error) {
	// Usually there are none: a quick look first keeps the delete, and the
	// write lock it takes, out of every startup.
	var one int
	if err := s.DB.QueryRowContext(ctx, `SELECT 1 FROM plays WHERE user = '' LIMIT 1`).Scan(&one); errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	r, err := s.DB.ExecContext(ctx, `DELETE FROM plays WHERE user = '' AND EXISTS (SELECT 1 FROM plays t
		WHERE t.user <> '' AND t.media_id = plays.media_id AND t.watched_at BETWEEN plays.watched_at - ?1 AND plays.watched_at + ?1)`, dedupeWindow)
	if err != nil {
		return 0, err
	}
	n, _ := r.RowsAffected()
	if n > 0 {
		s.changed(ctx)
	}
	return n, nil
}

// MergeResult says what combining two names did.
type MergeResult struct {
	Moved, Duplicates int64
}

// MergePerson moves everything recorded under from onto to and removes the
// plays that were the same watch recorded twice (the same title within the
// usual three hours). Plays arriving later under from are recorded under to.
func (s *Store) MergePerson(ctx context.Context, from, to string) (MergeResult, error) {
	var res MergeResult
	if from == "" || to == "" || strings.EqualFold(from, to) {
		return res, nil
	}
	err := s.InTx(ctx, func(ctx context.Context) error {
		q := s.q(ctx)
		r, err := q.ExecContext(ctx, `DELETE FROM plays WHERE user = ?1 AND EXISTS (SELECT 1 FROM plays t
			WHERE t.user = ?2 AND t.media_id = plays.media_id AND t.watched_at BETWEEN plays.watched_at - ?3 AND plays.watched_at + ?3)`,
			from, to, dedupeWindow)
		if err != nil {
			return err
		}
		res.Duplicates, _ = r.RowsAffected()
		if r, err = q.ExecContext(ctx, `UPDATE OR IGNORE plays SET user = ? WHERE user = ?`, to, from); err != nil {
			return err
		}
		res.Moved, _ = r.RowsAffected()
		if _, err := q.ExecContext(ctx, `DELETE FROM plays WHERE user = ?`, from); err != nil { // exact copies the update skipped
			return err
		}
		for _, stmt := range []string{
			`INSERT OR IGNORE INTO ratings(media_id, user, rating, rated_at, source) SELECT media_id, ?2, rating, rated_at, source FROM ratings WHERE user = ?1`,
			`DELETE FROM ratings WHERE user = ?1`,
			`UPDATE sessions SET user = ?2 WHERE user = ?1`,
			`UPDATE plex_streams SET user = ?2 WHERE user = ?1`,
			`UPDATE shelf_events SET user = ?2 WHERE user = ?1`,
			`UPDATE OR IGNORE rec_ignores SET user = ?2 WHERE user = ?1`,
			`UPDATE rec_runs SET user = ?2 WHERE user = ?1`,
		} {
			args := []any{from, to}
			if !strings.Contains(stmt, "?2") {
				args = args[:1] // the driver refuses an argument the statement doesn't use
			}
			if _, err := q.ExecContext(ctx, stmt, args...); err != nil {
				return err
			}
		}
		// Auto-delete rules name people too.
		rows, err := q.QueryContext(ctx, `SELECT instance, arr_id, users FROM autodelete_rules`)
		if err != nil {
			return err
		}
		type rule struct {
			inst  string
			id    int64
			users []string
		}
		var change []rule
		for rows.Next() {
			var r rule
			var raw string
			if err := rows.Scan(&r.inst, &r.id, &raw); err != nil {
				rows.Close()
				return err
			}
			if json.Unmarshal([]byte(raw), &r.users) == nil && renameIn(r.users, from, to) {
				change = append(change, r)
			}
		}
		rows.Close()
		for _, r := range change {
			b, _ := json.Marshal(dedupeNames(r.users))
			if _, err := q.ExecContext(ctx, `UPDATE autodelete_rules SET users = ? WHERE instance = ? AND arr_id = ?`, string(b), r.inst, r.id); err != nil {
				return err
			}
		}
		aliases := map[string]string{}
		if v, _ := s.GetKV(ctx, aliasKey); v != "" {
			_ = json.Unmarshal([]byte(v), &aliases)
		}
		aliases[strings.ToLower(from)] = to
		for k, v := range aliases { // anything combined into from now goes to to
			if strings.EqualFold(v, from) {
				aliases[k] = to
			}
		}
		b, _ := json.Marshal(aliases)
		_, err = q.ExecContext(ctx, `INSERT INTO kv(k, v) VALUES(?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v`, aliasKey, string(b))
		return err
	})
	if err != nil {
		return res, err
	}
	aliasCache.mu.Lock()
	aliasCache.ok = false
	aliasCache.mu.Unlock()
	s.changed(ctx)
	return res, nil
}

func renameIn(names []string, from, to string) bool {
	changed := false
	for i, n := range names {
		if strings.EqualFold(n, from) {
			names[i], changed = to, true
		}
	}
	return changed
}

func dedupeNames(names []string) []string {
	seen := map[string]bool{}
	out := names[:0]
	for _, n := range names {
		if !seen[strings.ToLower(n)] {
			seen[strings.ToLower(n)] = true
			out = append(out, n)
		}
	}
	return out
}
