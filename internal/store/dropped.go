package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// DroppedShow is a show one person has stopped watching.
type DroppedShow struct {
	Title     string
	DroppedAt int64
}

func showKey(title string) string { return strings.ToLower(strings.TrimSpace(title)) }

// DropShow stops reminders about a show for one person. Plays of it are
// still recorded; nothing but UndropShow brings the reminders back.
func (s *Store) DropShow(ctx context.Context, user, title string) error {
	user, title = s.canonical(ctx, user), strings.TrimSpace(title)
	if user == "" || title == "" {
		return errors.New("a person and a show are needed")
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO dropped_shows(user,title_key,title,dropped_at) VALUES(?,?,?,?)
		ON CONFLICT(user,title_key) DO NOTHING`, user, showKey(title), title, time.Now().Unix())
	return err
}

// UndropShow brings a dropped show's reminders back.
func (s *Store) UndropShow(ctx context.Context, user, title string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM dropped_shows WHERE user=? AND title_key=?`, s.canonical(ctx, user), showKey(title))
	return err
}

// DroppedShows lists one person's dropped shows, most recent first.
func (s *Store) DroppedShows(ctx context.Context, user string) ([]DroppedShow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT title, dropped_at FROM dropped_shows WHERE user=? ORDER BY dropped_at DESC, title`, s.canonical(ctx, user))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DroppedShow
	for rows.Next() {
		var d DroppedShow
		if err := rows.Scan(&d.Title, &d.DroppedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DroppedSet is one person's dropped shows by lower-case title.
func (s *Store) DroppedSet(ctx context.Context, user string) map[string]bool {
	out := map[string]bool{}
	list, err := s.DroppedShows(ctx, user)
	if err != nil {
		return out
	}
	for _, d := range list {
		out[showKey(d.Title)] = true
	}
	return out
}

// IsDropped reports whether one person has dropped a show.
func (s *Store) IsDropped(ctx context.Context, user, title string) bool {
	var n int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM dropped_shows WHERE user=? AND title_key=?`, s.canonical(ctx, user), showKey(title)).Scan(&n)
	return n > 0
}
