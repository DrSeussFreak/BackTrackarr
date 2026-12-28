package core

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// bigPlaylists writes a playlists backup whose earlier versions are most of
// it, as they are in a real one.
func bigPlaylists(w io.Writer, playlists, versions, items int) {
	b := bufio.NewWriter(w)
	defer b.Flush()
	list := func(n int) {
		b.WriteString("[")
		for i := range n {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(b, `{"title":"Item %d with a title of ordinary length","guid":"plex://episode/%024d"}`, i, i)
		}
		b.WriteString("]")
	}
	b.WriteString(`{"format":"backtrackarr-playlists","version":1,"created":"2026-12-01T00:00:00Z","app":"BackTrackarr","playlists":[`)
	for p := range playlists {
		if p > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(b, `{"kind":"playlist","owner":"user%d","title":"List %d","smart":false,"item_count":99999,"items":`, p%3, p)
		list(items)
		b.WriteString(`,"versions":[`)
		for v := range versions {
			if v > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(b, `{"at":%d,"title":"Old","smart":false,"items":`, v+1)
			list(items)
			b.WriteString("}")
		}
		b.WriteString("]}")
	}
	b.WriteString("]}")
}

// Opening the Restore page once read the file whole and ran a small
// container out of memory. About 60 MB here must stay within a few.
func TestBigPlaylistsBackupStaysSmall(t *testing.T) {
	r, w := io.Pipe()
	go func() { bigPlaylists(w, 20, 50, 500); w.Close() }()
	heap := func() uint64 {
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before, most, n := heap(), uint64(0), 0
	b, err := readPlaylists(r, false, func(p BackupPlaylist) {
		n++
		most = max(most, heap())
		if len(p.Items) != 500 || p.Versions != nil || p.Title != fmt.Sprintf("List %d", n-1) {
			t.Errorf("playlist %d: %q, %d items, %d versions", n-1, p.Title, len(p.Items), len(p.Versions))
		}
	})
	if err != nil || n != 20 || b.Created == "" {
		t.Fatalf("%d playlists: %v", n, err)
	}
	if most > before+8<<20 {
		t.Fatalf("held %d MB", (most-before)>>20)
	}
}

func TestPlaylistsFileIsReadByPick(t *testing.T) {
	eng, _, _ := testEngine(t, newFakePlex("srvA"), nil)
	var sb strings.Builder
	bigPlaylists(&sb, 6, 2, 3)
	name, err := eng.SavePlaylistUpload(strings.NewReader(sb.String()))
	if err != nil {
		t.Fatal(err)
	}
	with := func(b *PlaylistBackup, err error) string {
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for i, p := range b.Playlists {
			if p.ItemCount != 3 {
				t.Errorf("playlist %d says it has %d items", i, p.ItemCount)
			}
			if len(p.Items) > 0 {
				out += fmt.Sprint(i)
			}
		}
		return out
	}
	for want, got := range map[string]string{
		"":       with(eng.PlaylistFileList(name)),
		"4":      with(eng.PlaylistFileFor(name, PlaylistPick{Index: 4})),
		"14":     with(eng.PlaylistFileFor(name, PlaylistPick{Index: -1, Owner: "USER1"})),
		"012345": with(eng.PlaylistFileFor(name, PlaylistPick{Index: -1})),
	} {
		if got != want {
			t.Errorf("items came with %q, want %q", got, want)
		}
	}
	whole, err := ReadPlaylistBackup(strings.NewReader(sb.String()))
	if err != nil || len(whole.Playlists) != 6 || len(whole.Playlists[5].Versions) != 2 {
		t.Fatalf("the whole file: %v", err)
	}
	for _, bad := range []string{"", "[]", `{"format":"backtrackarr-playlists","playlists":{}}`, sb.String()[:sb.Len()/2]} {
		if _, err := eng.SavePlaylistUpload(strings.NewReader(bad)); err == nil {
			t.Errorf("%.40q should be refused", bad)
		}
	}
	if b, err := ReadPlaylistBackup(strings.NewReader(`{"format":"backtrackarr-playlists","version":1,"playlists":null}`)); err != nil || len(b.Playlists) != 0 {
		t.Errorf("no playlists is fine: %v", err)
	}
}

// The Restore page shows a backup from its kept list, without reading the
// file, and the list goes when the file does.
func TestPlaylistsBackupListIsKept(t *testing.T) {
	eng, st, _ := testEngine(t, newFakePlex("srvA"), nil)
	ctx := context.Background()
	if err := eng.ArchivePlex(ctx, true, noReport); err != nil {
		t.Fatal(err)
	}
	made := eng.PlaylistFiles()[0].Name
	var sb strings.Builder
	bigPlaylists(&sb, 6, 2, 3)
	loaded, err := eng.SavePlaylistUpload(strings.NewReader(sb.String()))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{made, loaded} {
		path := filepath.Join(eng.playlistDir(), name)
		read, err := eng.loadPlaylists(name, func(int, *BackupPlaylist) bool { return false })
		if err != nil {
			t.Fatal(err)
		}
		whole, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// The same size, but nothing that can be read.
		if err := os.WriteFile(path, make([]byte, len(whole)), 0o600); err != nil {
			t.Fatal(err)
		}
		kept, err := eng.PlaylistFileList(name)
		if err != nil {
			t.Fatalf("%s was read instead of its list: %v", name, err)
		}
		if len(kept.Playlists) == 0 || kept.Created != read.Created || !reflect.DeepEqual(kept.Playlists, read.Playlists) {
			t.Errorf("%s: list differs from the file:\n%+v\n%+v", name, kept, read)
		}
		// Another size is another file: the list is not trusted.
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.PlaylistFileList(name); err == nil {
			t.Errorf("%s: a changed file was not read again", name)
		}
		if err := os.WriteFile(path, whole, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// A backup from before lists were kept gets one at the next hourly check.
	if err := st.DeleteKV(ctx, playlistListKey+made); err != nil {
		t.Fatal(err)
	}
	if p, err := eng.AutoPlaylistBackup(ctx); err != nil || p != "" {
		t.Fatalf("nothing changed: %q %v", p, err)
	}
	if v, _ := st.GetKV(ctx, playlistListKey+made); v == "" {
		t.Error("no list was made for the newest backup")
	}

	eng.keepNewest(false, 0)
	if v, _ := st.GetKV(ctx, playlistListKey+made); v != "" {
		t.Error("the list outlived its file")
	}
	if _, err := eng.PlaylistFileList(made); !errors.Is(err, errPlaylistFileGone) {
		t.Errorf("removed file: %v", err)
	}
	if v, _ := st.GetKV(ctx, playlistListKey+loaded); v == "" {
		t.Error("the other file lost its list")
	}
}
