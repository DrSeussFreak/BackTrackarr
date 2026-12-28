package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

var errNotPlaylists = errors.New("this isn't a BackTrackarr playlists backup file")

// ReadPlaylistBackup reads a whole playlists backup file, with every earlier
// version. Those can take more memory than a small container has, so pages
// and restores use readPlaylists instead.
func ReadPlaylistBackup(r io.Reader) (*PlaylistBackup, error) {
	var all []BackupPlaylist
	b, err := readPlaylists(r, true, func(p BackupPlaylist) { all = append(all, p) })
	if err != nil {
		return nil, err
	}
	b.Playlists = all
	return b, nil
}

// readPlaylists hands over a backup file's playlists one at a time, holding
// no more than one playlist and one earlier version. The Restore page once
// read the file whole, which took more memory than a small container has, so
// opening it restarted the app (December 2026).
func readPlaylists(r io.Reader, versions bool, each func(BackupPlaylist)) (*PlaylistBackup, error) {
	d := json.NewDecoder(r)
	var b PlaylistBackup
	err := eachField(d, func(key string) error {
		switch key {
		case "format":
			return d.Decode(&b.Format)
		case "version":
			return d.Decode(&b.Version)
		case "created":
			return d.Decode(&b.Created)
		case "app":
			return d.Decode(&b.App)
		case "playlists":
			return eachElement(d, func() error {
				p, err := readPlaylist(d, versions)
				if err == nil {
					each(p)
				}
				return err
			})
		}
		return skipValue(d)
	})
	if err != nil || b.Format != PlaylistBackupFormat {
		return nil, errNotPlaylists
	}
	if b.Version > 1 {
		return nil, errors.New("this backup was made by a newer BackTrackarr; update this server first")
	}
	return &b, nil
}

func readPlaylist(d *json.Decoder, versions bool) (BackupPlaylist, error) {
	var p BackupPlaylist
	rest := map[string]json.RawMessage{}
	err := eachField(d, func(key string) error {
		switch key {
		case "items":
			return eachElement(d, func() error {
				var it store.ListItem
				if err := d.Decode(&it); err != nil {
					return err
				}
				p.Items = append(p.Items, it)
				return nil
			})
		case "versions":
			return eachElement(d, func() error {
				if !versions {
					return skipValue(d)
				}
				var v ListVersion
				if err := d.Decode(&v); err != nil {
					return err
				}
				p.Versions = append(p.Versions, v)
				return nil
			})
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return err
		}
		rest[key] = v
		return nil
	})
	if err != nil {
		return p, err
	}
	items := p.Items
	b, err := json.Marshal(rest)
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(b, &p.PlexList)
	p.Items = items
	return p, err
}

// skipValue passes over the next value.
func skipValue(d *json.Decoder) error {
	var v json.RawMessage
	return d.Decode(&v)
}

func eachField(d *json.Decoder, field func(key string) error) error {
	if t, err := d.Token(); err != nil {
		return err
	} else if t != json.Delim('{') {
		return errNotPlaylists
	}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		key, ok := t.(string)
		if !ok {
			return errNotPlaylists
		}
		if err := field(key); err != nil {
			return err
		}
	}
	_, err := d.Token()
	return err
}

func eachElement(d *json.Decoder, element func() error) error {
	t, err := d.Token()
	if err != nil || t == nil { // null is no elements
		return err
	}
	if t != json.Delim('[') {
		return errNotPlaylists
	}
	for d.More() {
		if err := element(); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}

// Reading a whole backup took half a minute on a big library (December
// 2026), so what the Restore page shows is kept in the database, one entry
// per file, removed with the file.
const playlistListKey = "playlist_backup|list|"

var (
	errNoPlaylistFile   = errors.New("no such playlists backup")
	errPlaylistFileGone = errors.New("that playlists backup is no longer kept")
)

func isPlaylistFile(name string) bool {
	return filepath.Base(name) == name && strings.HasPrefix(name, playlistFilePrefix)
}

// add appends p, without its earlier versions, and without its items unless
// they are wanted.
func (b *PlaylistBackup) add(p BackupPlaylist, items bool) {
	if !p.Smart {
		p.ItemCount = len(p.Items)
	}
	if !items {
		p.Items = nil
	}
	p.Versions = nil
	b.Playlists = append(b.Playlists, p)
}

// savedPlaylistList is a file's list as kept; Size tells whether it is still
// the same file.
type savedPlaylistList struct {
	Size int64           `json:"size"`
	List *PlaylistBackup `json:"list"`
}

// savePlaylistList keeps a file's list. Without it the file is read instead,
// so failing only makes the page slower.
func (e *Engine) savePlaylistList(name string, list *PlaylistBackup) {
	fi, err := os.Stat(filepath.Join(e.playlistDir(), name))
	if err == nil {
		var v []byte
		if v, err = json.Marshal(savedPlaylistList{fi.Size(), list}); err == nil {
			err = e.st.SetKV(context.Background(), playlistListKey+name, string(v))
		}
	}
	if err != nil {
		e.log.Warn("keep list of playlists backup", "file", name, "err", err)
	}
}

// PlaylistFileList is what a kept backup holds, for choosing from: names and
// item counts, without the items.
func (e *Engine) PlaylistFileList(name string) (*PlaylistBackup, error) {
	if !isPlaylistFile(name) {
		return nil, errNoPlaylistFile
	}
	e.plFile.Lock()
	defer e.plFile.Unlock() // two people opening the page read a file once
	fi, err := os.Stat(filepath.Join(e.playlistDir(), name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, errPlaylistFileGone
	} else if err != nil {
		return nil, err
	}
	var kept savedPlaylistList
	if v, _ := e.st.GetKV(context.Background(), playlistListKey+name); v != "" &&
		json.Unmarshal([]byte(v), &kept) == nil && kept.List != nil && kept.Size == fi.Size() {
		return kept.List, nil
	}
	b, err := e.loadPlaylists(name, func(int, *BackupPlaylist) bool { return false })
	if err != nil {
		return nil, err
	}
	e.savePlaylistList(name, b)
	return b, nil
}

// PlaylistFileFor reads a kept backup for a restore, with the items of the
// playlists picked and no others.
func (e *Engine) PlaylistFileFor(name string, pick PlaylistPick) (*PlaylistBackup, error) {
	return e.loadPlaylists(name, func(i int, p *BackupPlaylist) bool { return pick.wants(i, &p.PlexList) })
}
