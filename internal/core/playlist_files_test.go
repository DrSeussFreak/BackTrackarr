package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

func TestAutoPlaylistFiles(t *testing.T) {
	f := newFakePlex("srvA")
	eng, st, _ := testEngine(t, f, nil)
	ctx := context.Background()
	if p, err := eng.AutoPlaylistBackup(ctx); err != nil || p != "" {
		t.Fatalf("no playlists yet, so no file: %q %v", p, err)
	}
	// Each archive run writes the file, but only when something changed.
	if err := eng.ArchivePlex(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	if got := eng.PlaylistFiles(); len(got) != 1 || got[0].Loaded {
		t.Fatalf("want one file after the first run: %+v", got)
	}
	// Into the next second, so the archiver's last-seen times move on, as
	// they do every hour on a real server. That alone isn't a change.
	time.Sleep(1100 * time.Millisecond)
	if err := eng.ArchivePlex(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	if got := eng.PlaylistFiles(); len(got) != 1 {
		t.Fatalf("nothing changed, so no new file: %+v", got)
	}
	f.mu.Lock()
	f.items["11"]["title"] = "Ronin (director's cut)"
	f.mu.Unlock()
	if err := eng.ArchivePlex(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	files := eng.PlaylistFiles()
	if len(files) != 2 {
		t.Fatalf("a changed playlist should write a new file: %+v", files)
	}
	b, err := eng.PlaylistFileFor(files[0].Name, PlaylistPick{Index: -1})
	if err != nil || len(b.Playlists) != 2 || !strings.Contains(b.Playlists[0].Items[1].Title+b.Playlists[1].Items[0].Title, "director") {
		t.Fatalf("newest file should hold the change: %v %+v", err, b)
	}

	// The newest 14 are kept.
	for range 16 {
		st.SetKV(ctx, playlistHashKey, "changed")
		if p, err := eng.AutoPlaylistBackup(ctx); err != nil || p == "" {
			t.Fatalf("forced change not written: %v", err)
		}
	}
	files = eng.PlaylistFiles()
	if len(files) != PlaylistFilesKeep {
		t.Fatalf("want %d files kept, got %d", PlaylistFilesKeep, len(files))
	}
	for i := 1; i < len(files); i++ {
		if files[i-1].Name < files[i].Name {
			t.Fatal("files should be newest first")
		}
	}
	// The newest is the last one written.
	all, _ := filepath.Glob(filepath.Join(eng.playlistDir(), "*"))
	if len(all) != PlaylistFilesKeep {
		t.Fatalf("stray files: %v", all)
	}

	// A loaded file is kept beside them, marked as loaded, and can be read back.
	r, _ := os.Open(filepath.Join(eng.playlistDir(), files[0].Name))
	name, err := eng.SavePlaylistUpload(r)
	r.Close()
	if err != nil || !strings.Contains(name, "-loaded") {
		t.Fatalf("upload: %q %v", name, err)
	}
	if _, err := eng.PlaylistFileList(name); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.PlaylistFileList("../../etc/passwd"); err == nil {
		t.Fatal("only files in the playlists folder can be loaded")
	}
	if _, err := eng.SavePlaylistUpload(strings.NewReader(`{"format":"other"}`)); err == nil {
		t.Fatal("a file that isn't a playlists backup should be refused")
	}
}

func TestRestorePlaylistsFromChosenBackup(t *testing.T) {
	f := newFakePlex("srvA")
	eng, _, _ := testEngine(t, f, nil)
	ctx := context.Background()
	if err := eng.ArchivePlex(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	files := eng.PlaylistFiles()
	if len(files) != 1 {
		t.Fatalf("files: %+v", files)
	}
	b, err := eng.PlaylistFileFor(files[0].Name, PlaylistPick{Index: -1})
	if err != nil {
		t.Fatal(err)
	}
	smartAt, staticAt := -1, -1
	for i, p := range b.Playlists {
		if p.Smart {
			smartAt = i
		} else {
			staticAt = i
		}
	}

	// Writes off: refused, and said plainly.
	if _, err := eng.RestoreFromBackup(ctx, b, PlaylistPick{Index: -1}, noReport); !errors.Is(err, plex.ErrReadOnly) {
		t.Fatalf("want read-only refusal, got %v", err)
	}
	eng.cfg.PlexAllowWrites, eng.plex.AllowWrites = true, true
	eng.users = nil

	// Everything is already on Plex with the same name and items: nothing is made.
	tally, err := eng.RestoreFromBackup(ctx, b, PlaylistPick{Index: -1}, noReport)
	if err != nil || tally.Created != 0 || tally.Already != 2 || len(f.writes) != 0 {
		t.Fatalf("existing playlists should be skipped: %v %+v %v", err, tally, f.writes)
	}

	// Same name, different items: a new playlist beside it, never a change.
	changed := *b
	changed.Playlists = append([]BackupPlaylist{}, b.Playlists...)
	changed.Playlists[staticAt].Items = changed.Playlists[staticAt].Items[:1]
	tally, err = eng.RestoreFromBackup(ctx, &changed, PlaylistPick{Index: staticAt}, noReport)
	if err != nil || tally.Created != 1 || len(f.writes) != 1 || !strings.Contains(f.writes[0], "POST /playlists?") ||
		!strings.Contains(f.writes[0], "%28from+backup+") || strings.Contains(f.writes[0], "smart=1") {
		t.Fatalf("want a new static playlist under a new name: %v %+v %v", err, tally, f.writes)
	}
	for _, w := range f.writes {
		if strings.HasPrefix(w, "DELETE") || strings.HasPrefix(w, "PUT /playlists/500") || strings.HasPrefix(w, "PUT /playlists/501") {
			t.Fatalf("an existing playlist was changed: %v", w)
		}
	}

	// For a person who doesn't have them: one smart playlist on its own,
	// then "restore all missing" for that person.
	f.writes = nil
	for i := range changed.Playlists {
		changed.Playlists[i].Owner = "bob"
	}
	changed.Playlists[staticAt] = b.Playlists[staticAt]
	changed.Playlists[staticAt].Owner = "bob"
	if _, err := eng.RestoreFromBackup(ctx, &changed, PlaylistPick{Index: smartAt}, noReport); err != nil {
		t.Fatal(err)
	}
	if len(f.writes) != 1 || !strings.Contains(f.writes[0], "smart=1") || !strings.Contains(f.writes[0], "bobtok") ||
		!strings.Contains(f.writes[0], "year%3E%3E%3D1990") {
		t.Fatalf("smart playlist should come back smart, with its filter, for bob: %v", f.writes)
	}
	f.writes = nil
	tally, err = eng.RestoreFromBackup(ctx, &changed, PlaylistPick{Index: -1, Owner: "Bob"}, noReport)
	if err != nil || tally.Created != 2 || len(f.writes) != 2 {
		t.Fatalf("restore all missing for bob: %v %+v %v", err, tally, f.writes)
	}
	// A playlist deleted before the backup only comes back on its own.
	changed.Playlists[staticAt].DeletedAt = 1
	f.writes = nil
	if tally, _ := eng.RestoreFromBackup(ctx, &changed, PlaylistPick{Index: -1}, noReport); tally.Created != 1 {
		t.Fatalf("deleted playlist restored in bulk: %+v", tally)
	}
	if _, err := eng.RestoreFromBackup(ctx, &changed, PlaylistPick{Index: 9}, noReport); err == nil {
		t.Fatal("a playlist that isn't in the backup should be refused")
	}
}
