package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Playlist backups. The Library archive already keeps every user's
// playlists (smart ones with their filter) and an earlier version each time
// one changes. This file lets a person see and put back an earlier version,
// and save every playlist to a file that can rebuild them on any server.

// ListVersion is one earlier state of an archived playlist or collection.
type ListVersion struct {
	At      int64            `json:"at"`
	Title   string           `json:"title"`
	Smart   bool             `json:"smart"`
	Content string           `json:"content,omitempty"` // smart filter
	Items   []store.ListItem `json:"items"`
}

// ListVersions returns the earlier versions of an archived list, newest first.
func (e *Engine) ListVersions(ctx context.Context, l *store.PlexList) ([]ListVersion, error) {
	return e.LatestListVersions(ctx, l, -1)
}

// LatestListVersions is ListVersions, only the newest few; all when limit is
// negative. Each holds the whole list, so a page asks for what it shows.
func (e *Engine) LatestListVersions(ctx context.Context, l *store.PlexList, limit int) ([]ListVersion, error) {
	vs, err := e.st.LatestVersions(ctx, l.Kind, l.ID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ListVersion, 0, len(vs))
	for _, v := range vs {
		var snap struct {
			List  json.RawMessage  `json:"list"`
			Items []store.ListItem `json:"items"`
		}
		if json.Unmarshal(v.Data, &snap) != nil {
			continue
		}
		lv := ListVersion{At: v.CapturedAt, Title: l.Title, Smart: l.Smart, Content: l.Content, Items: snap.Items}
		if len(snap.List) > 0 && string(snap.List) != "null" {
			if it, err := plex.ParseLibItem(snap.List); err == nil {
				if it.Title != "" {
					lv.Title = it.Title
				}
				lv.Smart = it.IsSmart()
				lv.Content = it.Content
			}
		}
		if lv.Items == nil {
			lv.Items = []store.ListItem{}
		}
		out = append(out, lv)
	}
	return out, nil
}

// listAsOf is l as it was in the earlier version captured at `at`.
func (e *Engine) listAsOf(ctx context.Context, l *store.PlexList, at int64) (*store.PlexList, error) {
	vs, err := e.ListVersions(ctx, l)
	if err != nil {
		return nil, err
	}
	for _, v := range vs {
		if v.At == at {
			old := *l
			old.Title, old.Smart, old.Content, old.Items, old.ItemCount = v.Title, v.Smart, v.Content, v.Items, len(v.Items)
			return &old, nil
		}
	}
	return nil, errors.New("that earlier version is no longer kept")
}

// PlaylistBackupFormat marks a playlists backup file.
const PlaylistBackupFormat = "backtrackarr-playlists"

// PlaylistBackup is the playlists backup file: every user's playlists, smart
// ones with their filter, each with its items and earlier versions.
type PlaylistBackup struct {
	Format    string           `json:"format"`
	Version   int              `json:"version"`
	Created   string           `json:"created"`
	App       string           `json:"app"`
	Playlists []BackupPlaylist `json:"playlists"`
}

// BackupPlaylist is one playlist in a backup file.
type BackupPlaylist struct {
	store.PlexList
	Versions []ListVersion `json:"versions,omitempty"`
}

// WritePlaylistBackup writes every archived playlist, including deleted ones
// and earlier versions, as a backup file.
func (e *Engine) WritePlaylistBackup(ctx context.Context, w io.Writer) error {
	return e.writePlaylistBackup(ctx, w, time.Now().UTC().Format(time.RFC3339), nil)
}

// writePlaylistBackup writes every playlist. created "" makes a fingerprint
// of the contents instead of a file: no time made and no last-seen times.
// each, when not nil, gets every playlist written.
//
// It writes one playlist at a time: holding them all, with every earlier
// version, took more than a 128 MB container has, so it was stopped and
// restarted every few minutes (December 2026).
func (e *Engine) writePlaylistBackup(ctx context.Context, w io.Writer, created string, each func(BackupPlaylist)) error {
	lists, err := e.st.Lists(ctx, "", "playlist", "")
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(w)
	head, err := json.Marshal(PlaylistBackup{Format: PlaylistBackupFormat, Version: 1, Created: created, App: "BackTrackarr " + model.Version})
	if err != nil {
		return err
	}
	// {"format":…,"app":…,"playlists":null} becomes {…,"playlists":[ … ]}.
	const tail = `"playlists":null}`
	if !bytes.HasSuffix(head, []byte(tail)) {
		return errors.New("playlists backup: unexpected header")
	}
	bw.Write(head[:len(head)-len(tail)])
	bw.WriteString("\"playlists\":[\n")
	first := true
	for _, short := range lists {
		if err := ctx.Err(); err != nil {
			return err
		}
		l, err := e.st.GetList(ctx, short.ID)
		if err != nil {
			return err
		}
		if l == nil {
			continue
		}
		vs, err := e.ListVersions(ctx, l)
		if err != nil {
			return err
		}
		if l.Items == nil {
			l.Items = []store.ListItem{}
		}
		if created == "" {
			// A fingerprint for "did anything change?": leave out when the
			// archiver last saw the playlist, which moves on every run.
			l.SeenAt = 0
		}
		one, err := json.Marshal(BackupPlaylist{PlexList: *l, Versions: vs})
		if err != nil {
			return err
		}
		if !first {
			bw.WriteString(",\n")
		}
		first = false
		if _, err := bw.Write(one); err != nil {
			return err
		}
		if each != nil {
			each(BackupPlaylist{PlexList: *l})
		}
	}
	bw.WriteString("\n]}\n")
	return bw.Flush()
}

// RestorePlaylistBackup recreates each playlist in a backup file for its
// owner on the current server. Playlists deleted before the backup was made
// are left out, and ones already there with the same name and items are
// skipped. Nothing is replaced.
func (e *Engine) RestorePlaylistBackup(ctx context.Context, b *PlaylistBackup, report func(string)) error {
	_, err := e.RestoreFromBackup(ctx, b, PlaylistPick{Index: -1}, report)
	return err
}
