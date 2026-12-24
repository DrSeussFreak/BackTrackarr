package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// PlexLibrary is one library on the Plex server, as the archive saw it.
type PlexLibrary struct {
	ID, Title string
}

// PlexLibraries lists the Plex libraries the archive knows, by name.
// plexLibrariesSQL reads only the plex_items_libs index.
const plexLibrariesSQL = `SELECT section_id, COALESCE(MAX(section_title), '') FROM plex_items INDEXED BY plex_items_libs
	WHERE section_id IS NOT NULL AND section_id <> '' AND deleted_at IS NULL
	GROUP BY section_id ORDER BY 2 COLLATE NOCASE, 1`

func (s *Store) PlexLibraries(ctx context.Context) ([]PlexLibrary, error) {
	rows, err := s.DB.QueryContext(ctx, plexLibrariesSQL)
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

// TitlesOnlyIn finds the shows and movies the archive holds only in the
// given libraries: shows by lower-case name, movies by "name|year", and
// movieNames for movie names held only there in every year.
func (s *Store) TitlesOnlyIn(ctx context.Context, hidden []string) (shows, movies, movieNames map[string]bool, err error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT type, LOWER(title), COALESCE(year, 0),
		COALESCE(section_id, '') IN (SELECT value FROM json_each(?))
		FROM plex_items WHERE deleted_at IS NULL AND type IN ('show', 'movie') AND title IS NOT NULL`, hiddenJSON(hidden))
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	in, out := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var typ, title string
		var year int
		var isHidden bool
		if err := rows.Scan(&typ, &title, &year, &isHidden); err != nil {
			return nil, nil, nil, err
		}
		keys := []string{"show:" + title}
		if typ == "movie" {
			keys = []string{"movie:" + title, "movie:" + title + "|" + fmt.Sprint(year)}
		}
		for _, k := range keys {
			if isHidden {
				in[k] = true
			} else {
				out[k] = true
			}
		}
	}
	shows, movies, movieNames = map[string]bool{}, map[string]bool{}, map[string]bool{}
	for k := range in {
		if out[k] {
			continue
		}
		switch {
		case strings.HasPrefix(k, "show:"):
			shows[k[5:]] = true
		case strings.Contains(k, "|"):
			movies[k[6:]] = true
		default:
			movieNames[k[6:]] = true
		}
	}
	return shows, movies, movieNames, rows.Err()
}

// TitleLibrary names one library holding a show or movie, for messages.
func (s *Store) TitleLibrary(ctx context.Context, typ, title string) string {
	var id string
	_ = s.DB.QueryRowContext(ctx, `SELECT COALESCE(section_id, '') FROM plex_items
		WHERE title = ? AND type = ? AND deleted_at IS NULL LIMIT 1`, typ, title).Scan(&id)
	return id
}

// NamedLibraries lists the Plex libraries holding a show, movie (any year
// when year is 0) or artist, by its exact name (so the title index is
// used: the archive can be millions of items). Items gone from Plex count
// too.
func (s *Store) NamedLibraries(ctx context.Context, typ, title string, year int) []string {
	if strings.TrimSpace(title) == "" {
		return nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT section_id FROM plex_items
		WHERE title = ? AND type = ? AND (? = 0 OR COALESCE(year, 0) = ?)
		AND section_id IS NOT NULL AND section_id <> '' ORDER BY section_id`, strings.TrimSpace(title), typ, year, year)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}
