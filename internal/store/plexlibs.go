package store

import (
	"context"
	"encoding/json"
)

// PlexLibrary is one library on the Plex server, as the archive saw it.
type PlexLibrary struct {
	ID, Title string
}

// PlexLibraries lists the Plex libraries the archive knows, by name.
func (s *Store) PlexLibraries(ctx context.Context) ([]PlexLibrary, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT section_id, COALESCE(MAX(section_title), '') FROM plex_items
		WHERE section_id IS NOT NULL AND section_id <> '' AND deleted_at IS NULL
		GROUP BY section_id ORDER BY 2 COLLATE NOCASE, 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PlexLibrary
	for rows.Next() {
		var l PlexLibrary
		if err := rows.Scan(&l.ID, &l.Title); err != nil {
			return nil, err
		}
		if l.Title == "" {
			l.Title = "Library " + l.ID
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// MediaLibraries says which Plex libraries hold a title (none if the
// archive doesn't know it).
func (s *Store) MediaLibraries(ctx context.Context, mediaID int64) ([]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT pi.section_id FROM media m
		JOIN plex_items pi ON pi.guid = m.plex_guid
		WHERE m.id = ? AND pi.section_id IS NOT NULL AND pi.section_id <> ''`, mediaID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func hiddenJSON(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	b, _ := json.Marshal(ids)
	return string(b)
}
