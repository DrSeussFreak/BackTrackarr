package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Playlist backups kept on the server. After each Plex archive run, and with
// each database backup, every playlist is written to a file in
// backups/playlists, in the same format as the download. A file is written
// only when something changed since the last one, and the newest 14 are
// kept. Files someone loads on the Restore page are kept there too (the
// newest 5). With encryption on, the files are encrypted like the database.

const (
	PlaylistFilesKeep  = 14
	loadedFilesKeep    = 5
	playlistHashKey    = "playlist_backup|hash"
	playlistFilePrefix = "playlists-"
	loadedMarker       = "-loaded"
	playlistTimeLayout = "20060102-150405"
)

// PlaylistFile is one playlists backup kept on the server.
type PlaylistFile struct {
	Name   string
	Made   int64
	Loaded bool // loaded from a file on the Restore page, not made here
}

func (e *Engine) playlistDir() string { return filepath.Join(e.st.BackupsDir(), "playlists") }

// PlaylistFiles lists the playlists backups here, newest first.
func (e *Engine) PlaylistFiles() []PlaylistFile {
	m, _ := filepath.Glob(filepath.Join(e.playlistDir(), playlistFilePrefix+"*.json*"))
	var out []PlaylistFile
	for _, p := range m {
		name := filepath.Base(p)
		if strings.HasSuffix(name, ".partial") {
			continue
		}
		stamp := strings.TrimPrefix(name, playlistFilePrefix)
		if len(stamp) < len(playlistTimeLayout) {
			continue
		}
		at, err := time.ParseInLocation(playlistTimeLayout, stamp[:len(playlistTimeLayout)], time.Local)
		if err != nil {
			continue
		}
		out = append(out, PlaylistFile{Name: name, Made: at.Unix(), Loaded: strings.Contains(name, loadedMarker)})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name > out[b].Name })
	return out
}

// newPlaylistFile picks an unused name for a file made now.
func (e *Engine) newPlaylistFile(tag string) string {
	base := playlistFilePrefix + time.Now().Format(playlistTimeLayout) + tag
	ext := ".json" + e.st.PrivateExt()
	p := filepath.Join(e.playlistDir(), base+ext)
	for i := 2; ; i++ {
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			return p
		}
		p = filepath.Join(e.playlistDir(), fmt.Sprintf("%s_%03d%s", base, i, ext)) // sorts after the first
	}
}

// keepNewest removes the older files of one kind beyond keep.
func (e *Engine) keepNewest(loaded bool, keep int) {
	n := 0
	for _, f := range e.PlaylistFiles() {
		if f.Loaded != loaded {
			continue
		}
		if n++; n > keep {
			os.Remove(filepath.Join(e.playlistDir(), f.Name))
			e.st.DeleteKV(context.Background(), playlistListKey+f.Name)
		}
	}
}

// AutoPlaylistBackup writes every playlist to a new file beside the backups,
// unless nothing changed since the last one. It returns the file written,
// or "" when it was skipped.
func (e *Engine) AutoPlaylistBackup(ctx context.Context) (string, error) {
	lists, err := e.st.Lists(ctx, "", "playlist", "")
	if err != nil || len(lists) == 0 {
		return "", err
	}
	// The contents without the time it was made, so an unchanged library
	// matches the last file.
	h := sha256.New()
	if err := e.writePlaylistBackup(ctx, h, "", nil); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	last, _ := e.st.GetKV(ctx, playlistHashKey)
	newest := ""
	for _, f := range e.PlaylistFiles() {
		if !f.Loaded {
			newest = f.Name
			break
		}
	}
	if last == sum && newest != "" {
		// The Restore page opens on this one: have its list ready.
		if _, err := e.PlaylistFileList(newest); err != nil {
			e.log.Warn("list playlists backup", "file", newest, "err", err)
		}
		return "", nil
	}
	p := e.newPlaylistFile("")
	created := time.Now().UTC().Format(time.RFC3339)
	list := &PlaylistBackup{Format: PlaylistBackupFormat, Version: 1, Created: created}
	if err := e.st.WritePrivateFile(p, func(w io.Writer) error {
		return e.writePlaylistBackup(ctx, w, created, func(p BackupPlaylist) { list.add(p, false) })
	}); err != nil {
		return "", err
	}
	e.savePlaylistList(filepath.Base(p), list)
	if err := e.st.SetKV(ctx, playlistHashKey, sum); err != nil {
		return p, err
	}
	e.keepNewest(false, PlaylistFilesKeep)
	return p, nil
}

// autoPlaylistBackup runs AutoPlaylistBackup where failing must not fail the caller.
func (e *Engine) autoPlaylistBackup(ctx context.Context, report func(string)) {
	p, err := e.AutoPlaylistBackup(ctx)
	switch {
	case err != nil:
		e.log.Warn("playlists backup", "err", err)
	case p != "":
		report("saved playlists backup " + filepath.Base(p))
	}
}

// SavePlaylistUpload keeps a playlists backup file someone loaded, so the
// Restore page can list and restore from it. It returns the kept name.
func (e *Engine) SavePlaylistUpload(r io.ReadSeeker) (string, error) {
	var all PlaylistBackup
	list, err := readPlaylists(r, false, func(p BackupPlaylist) { all.add(p, false) })
	if err != nil {
		return "", err
	}
	list.Playlists = all.Playlists
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	p := e.newPlaylistFile(loadedMarker)
	if err := e.st.WritePrivateFile(p, func(w io.Writer) error { _, err := io.Copy(w, r); return err }); err != nil {
		return "", err
	}
	e.savePlaylistList(filepath.Base(p), list)
	e.keepNewest(true, loadedFilesKeep)
	return filepath.Base(p), nil
}

// loadPlaylists reads one playlists backup kept here, without earlier
// versions. Playlists that keep says no to come without their items.
func (e *Engine) loadPlaylists(name string, keep func(i int, p *BackupPlaylist) bool) (*PlaylistBackup, error) {
	if !isPlaylistFile(name) {
		return nil, errNoPlaylistFile
	}
	var b *PlaylistBackup
	err := e.st.ReadPrivateFile(filepath.Join(e.playlistDir(), name), func(r io.Reader) error {
		var all PlaylistBackup
		var err error
		b, err = readPlaylists(r, false, func(p BackupPlaylist) { all.add(p, keep(len(all.Playlists), &p)) })
		if err == nil {
			b.Playlists = all.Playlists
		}
		return err
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil, errPlaylistFileGone
	}
	return b, err
}

// ---------- restoring playlists from a backup ----------

// PlaylistPick chooses what to restore from a backup: one playlist (Index),
// or every playlist that existed when the backup was made, for one owner
// (Owner) or everyone (Index -1, no Owner).
type PlaylistPick struct {
	Index int
	Owner string
}

func (p PlaylistPick) wants(i int, l *store.PlexList) bool {
	switch {
	case p.Index >= 0:
		return i == p.Index
	case l.DeletedAt != 0 || l.Owner == "":
		return false // deleted before the backup: only restored one at a time
	}
	return p.Owner == "" || strings.EqualFold(l.Owner, p.Owner)
}

// PlaylistTally counts what a restore did.
type PlaylistTally struct {
	Created, Already, Failed int
	Problems                 []string
}

func (t PlaylistTally) String() string {
	return fmt.Sprintf("%d created, %d already there, %d failed", t.Created, t.Already, t.Failed)
}

// RestoreFromBackup recreates the picked playlists, each for its owner, as
// new playlists. It never changes or deletes one: a playlist already there
// with the same name and items (a smart one: the same name) is skipped, and
// when the name is taken by a different playlist the restored one gets
// "(from backup <date>)" after its name. Smart playlists come back smart.
func (e *Engine) RestoreFromBackup(ctx context.Context, b *PlaylistBackup, pick PlaylistPick, report func(string)) (PlaylistTally, error) {
	var t PlaylistTally
	if err := e.writesAllowed(); err != nil {
		return t, err
	}
	machine, err := e.MachineID(ctx)
	if err != nil {
		return t, err
	}
	suffix := " (restored)"
	if at, err := time.Parse(time.RFC3339, b.Created); err == nil {
		suffix = " (from backup " + at.Local().Format("Jan 2, 2006") + ")"
	}
	rs := &restorer{e: e, machine: machine, suffix: suffix, existing: map[string][]plexPlaylist{}}
	for i := range b.Playlists {
		l := b.Playlists[i].PlexList
		if !pick.wants(i, &l) {
			continue
		}
		if l.Owner == "" {
			return t, errors.New("this playlist has no owner in the backup")
		}
		made, title, err := rs.restore(ctx, &l)
		switch {
		case err != nil:
			t.Failed++
			if len(t.Problems) < 3 {
				t.Problems = append(t.Problems, fmt.Sprintf("%s (%s): %v", l.Title, e.PersonName(ctx, l.Owner), err))
			}
			e.log.Warn("restore playlist", "title", l.Title, "owner", l.Owner, "err", err)
		case made:
			t.Created++
			report(fmt.Sprintf("created %q for %s", title, e.PersonName(ctx, l.Owner)))
		default:
			t.Already++
		}
		report(t.String())
	}
	if pick.Index >= len(b.Playlists) {
		return t, errors.New("that playlist isn't in this backup")
	}
	if t.Failed > 0 {
		return t, fmt.Errorf("%s: %s", t, strings.Join(t.Problems, "; "))
	}
	return t, nil
}

type plexPlaylist struct {
	key, title string
	smart      bool
}

// restorer remembers each user's playlists during one restore.
type restorer struct {
	e        *Engine
	machine  string
	suffix   string
	existing map[string][]plexPlaylist
}

func (r *restorer) playlists(ctx context.Context, u *PlexUser) ([]plexPlaylist, error) {
	if have, ok := r.existing[u.Name]; ok {
		return have, nil
	}
	raw, err := u.Client.Playlists(ctx)
	if err != nil {
		return nil, err
	}
	var out []plexPlaylist
	for _, m := range raw {
		if it, err := plex.ParseLibItem(m); err == nil {
			out = append(out, plexPlaylist{key: it.RatingKey, title: it.Title, smart: it.IsSmart()})
		}
	}
	r.existing[u.Name] = out
	return out, nil
}

func (r *restorer) itemKeys(ctx context.Context, u *PlexUser, key string) (map[string]bool, error) {
	out := map[string]bool{}
	err := u.Client.All(ctx, "/playlists/"+key+"/items", nil, 200, func(page []json.RawMessage) error {
		for _, m := range page {
			if it, err := plex.ParseLibItem(m); err == nil && it.RatingKey != "" {
				out[it.RatingKey] = true
			}
		}
		return nil
	})
	return out, err
}

// restore creates l for its owner unless it is already there. It reports
// whether it made one, and under what name.
func (r *restorer) restore(ctx context.Context, l *store.PlexList) (bool, string, error) {
	u, err := r.e.userClient(ctx, l.Owner)
	if err != nil {
		return false, "", err
	}
	have, err := r.playlists(ctx, u)
	if err != nil {
		return false, "", err
	}
	smart := l.Smart && l.Kind == "playlist"
	var uri string
	var keys []string
	if smart {
		if uri, err = plex.SmartURI(r.machine, l.Content); err != nil {
			return false, "", fmt.Errorf("its smart filter can't be used: %w", err)
		}
	} else {
		if keys, _, err = r.e.mapItems(ctx, r.machine, l); err != nil {
			return false, "", err
		}
		if len(keys) == 0 {
			return false, "", fmt.Errorf("none of its %d items are on this server", len(l.Items))
		}
	}
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	for _, title := range []string{l.Title, l.Title + r.suffix} {
		taken := false
		for _, p := range have {
			if !strings.EqualFold(p.title, title) {
				continue
			}
			taken = true
			if smart && p.smart {
				return false, title, nil // the same smart playlist is there
			}
			if !smart && !p.smart {
				got, err := r.itemKeys(ctx, u, p.key)
				if err != nil {
					return false, "", err
				}
				if sameKeys(got, want) {
					return false, title, nil
				}
			}
		}
		if taken {
			continue
		}
		ptype := playlistTypeFor(l)
		key := ""
		if smart {
			key, err = u.Client.CreatePlaylist(ctx, title, ptype, true, uri)
		} else {
			err = createStatic(ctx, u.Client, r.machine, title, ptype, keys)
		}
		if err != nil {
			return false, "", err
		}
		r.existing[u.Name] = append(have, plexPlaylist{key: key, title: title, smart: smart})
		return true, title, nil
	}
	return false, "", fmt.Errorf("%s already has different playlists named %q and %q", u.Name, l.Title, l.Title+r.suffix)
}

func sameKeys(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}
