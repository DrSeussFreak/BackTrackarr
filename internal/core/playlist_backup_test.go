package core

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func TestPlaylistVersionsAndBackupFile(t *testing.T) {
	f := newFakePlex("srvA")
	eng, st, _ := testEngine(t, f, nil)
	ctx := context.Background()
	if err := eng.ArchivePlex(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	// A change to a playlist's items keeps the version before.
	f.mu.Lock()
	old, _ := f.items["11"]["title"].(string)
	f.items["11"]["title"] = "Renamed in Plex"
	f.mu.Unlock()
	if err := eng.ArchivePlex(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	lists, _ := st.Lists(ctx, "srvA", "playlist", "alice")
	var static int64
	for _, l := range lists {
		if !l.Smart {
			static = l.ID
		}
	}
	l, _ := st.GetList(ctx, static)
	vs, err := eng.ListVersions(ctx, l)
	if err != nil || len(vs) != 1 {
		t.Fatalf("want 1 earlier version, got %d (%v)", len(vs), err)
	}
	if vs[0].Title != "Heist night" || len(vs[0].Items) != 2 || !strings.Contains(vs[0].Items[1].Title, old) {
		t.Fatalf("earlier version wrong: %+v", vs[0])
	}

	eng.cfg.PlexAllowWrites, eng.plex.AllowWrites = true, true
	eng.users = nil
	if err := eng.CopyList(ctx, CopyRequest{ListID: static, ToUser: "bob", Version: vs[0].At}, noReport); err != nil {
		t.Fatal(err)
	}
	if len(f.writes) != 1 || !strings.Contains(f.writes[0], "metadata%2F10%2C11") {
		t.Fatalf("earlier version not copied: %v", f.writes)
	}
	if err := eng.CopyList(ctx, CopyRequest{ListID: static, ToUser: "bob", Version: 1}, noReport); err == nil {
		t.Fatal("a version that isn't kept should be refused")
	}

	// The backup file holds both playlists, the smart filter and the versions.
	var buf bytes.Buffer
	if err := eng.WritePlaylistBackup(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	b, err := ReadPlaylistBackup(bytes.NewReader(buf.Bytes()))
	if err != nil || len(b.Playlists) != 2 {
		t.Fatalf("backup read back wrong: %v, %d playlists", err, len(b.Playlists))
	}
	versions, smartKept := 0, false
	for _, p := range b.Playlists {
		versions += len(p.Versions)
		if p.Smart && strings.Contains(p.Content, "directory") {
			smartKept = true
		}
	}
	if versions != 2 || !smartKept { // both playlists hold the renamed item
		t.Fatalf("backup missing versions (%d) or smart filter (%v)", versions, smartKept)
	}
	if _, err := ReadPlaylistBackup(strings.NewReader(`{"format":"something else"}`)); err == nil {
		t.Fatal("a file that isn't a playlists backup should be refused")
	}

	// Restoring for the same owner skips what's already there; for a new owner it creates both.
	f.writes = nil
	if err := eng.RestorePlaylistBackup(ctx, b, noReport); err != nil || len(f.writes) != 0 {
		t.Fatalf("existing playlists should be skipped: %v %v", err, f.writes)
	}
	for i := range b.Playlists {
		b.Playlists[i].Owner = "bob"
	}
	if err := eng.RestorePlaylistBackup(ctx, b, noReport); err != nil || len(f.writes) != 2 {
		t.Fatalf("want 2 playlists created from the file: %v %v", err, f.writes)
	}
	if !strings.Contains(f.writes[0]+f.writes[1], "smart=1") {
		t.Fatalf("smart playlist should stay smart: %v", f.writes)
	}
}
