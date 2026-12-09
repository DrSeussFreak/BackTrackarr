package store

import (
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func rowsIn(t *testing.T, db interface {
	QueryRow(string, ...any) *sql.Row
}, q string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func TestPartsChoiceAndLabels(t *testing.T) {
	ctx := context.Background()
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if st.BackupPartsChoice(ctx) != nil {
		t.Fatal("everything should be the default")
	}
	if err := st.SetBackupPartsChoice(ctx, []string{"ratings", "nonsense", "history"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(st.BackupPartsChoice(ctx), ","); got != "history,ratings" {
		t.Fatalf("choice %q", got)
	}
	if got := PartsText(st.BackupPartsChoice(ctx)); got != "History, ratings" {
		t.Fatalf("label %q", got)
	}
	var all []string
	for _, p := range BackupParts {
		all = append(all, p.Key)
	}
	if err := st.SetBackupPartsChoice(ctx, all); err != nil || st.BackupPartsChoice(ctx) != nil {
		t.Fatal("every part ticked is everything")
	}
	if p := partsFromName("/x/backtrackarr-20261209-040000-only-history-ratings.db.zst"); strings.Join(p, ",") != "history,ratings" {
		t.Fatalf("parts from name: %v", p)
	}
	if partsFromName("backtrackarr-20261209-040000.7z") != nil || PartsText(nil) != "Everything" {
		t.Fatal("a plain name is everything")
	}
}

// seedParts adds a little of each kind of data, and returns the id of the
// title that only has a play.
func seedParts(t *testing.T, st *Store) int64 {
	t.Helper()
	ctx := context.Background()
	only := model.Media{Kind: model.Movie, Title: "OnlyPlayed", IDs: model.IDs{IMDB: "tt1"}}
	rated := model.Media{Kind: model.Movie, Title: "Rated", IDs: model.IDs{IMDB: "tt2"}}
	for _, m := range []*model.Media{&only, &rated} {
		if err := st.UpsertMedia(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.RecordPlay(ctx, only.ID, "me", time.Unix(1700000000, 0), "test", "", false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetRating(ctx, rated.ID, "me", 8, time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
	for _, l := range []*PlexList{
		{ServerID: "srv", Kind: "playlist", Owner: "me", RatingKey: "500", Title: "Old playlist", Items: []ListItem{{Title: "Heat", Type: "movie"}}},
		{ServerID: "srv", Kind: "collection", RatingKey: "700", SectionID: "1", Title: "Mann", Items: []ListItem{{Title: "Heat", Type: "movie"}}},
	} {
		if _, err := st.SaveList(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetKV(ctx, "people|settings", "kept"); err != nil {
		t.Fatal(err)
	}
	return only.ID
}

func TestPartialBackupAndRestore(t *testing.T) {
	for _, format := range []string{"plain", "encrypted", "standard"} {
		t.Run(format, func(t *testing.T) {
			ctx := context.Background()
			dir := t.TempDir()
			var st *Store
			if format == "plain" {
				var err error
				if st, err = Open(dir); err != nil {
					t.Fatal(err)
				}
			} else {
				st = openEncrypted(t, dir, writeKeyFile(t, 3))
				if format == "standard" {
					rec, _ := st.PendingRecoveryKey(ctx)
					if err := st.EnableStandardBackups(ctx, rec); err != nil {
						t.Fatal(err)
					}
				}
			}
			defer st.Close()
			onlyID := seedParts(t, st)

			full, err := st.Backup(ctx, 7)
			if err != nil {
				t.Fatal(err)
			}
			if err := st.SetBackupPartsChoice(ctx, []string{"playlists", "history"}); err != nil {
				t.Fatal(err)
			}
			time.Sleep(1100 * time.Millisecond) // names are to the second
			part, err := st.Backup(ctx, 7)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(filepath.Base(part), "-only-history-playlists") {
				t.Fatalf("partial name %s", part)
			}
			list := st.Backups(ctx)
			if len(list) != 2 || list[0].PartsText() != "History, Plex playlists" || list[1].PartsText() != "Everything" ||
				!list[0].Partial() || list[1].Partial() || list[0].Check == nil || !list[0].Check.OK {
				t.Fatalf("backup list: %+v", list)
			}

			// What's inside: the chosen parts, nothing of the others.
			work := t.TempDir()
			p, key, err := st.openBackupCopy(ctx, part, work)
			if err != nil {
				t.Fatal(err)
			}
			dsn, _ := sqliteDSN(p, key, "mode=ro")
			db, err := sql.Open("sqlite3", dsn)
			if err != nil {
				t.Fatal(err)
			}
			for q, want := range map[string]int{
				`SELECT COUNT(*) FROM plays`:                             1,
				`SELECT COUNT(*) FROM ratings`:                           0,
				`SELECT COUNT(*) FROM plex_lists WHERE kind='playlist'`:  1,
				`SELECT COUNT(*) FROM plex_lists WHERE kind<>'playlist'`: 0,
				`SELECT COUNT(*) FROM plex_list_items`:                   1,
				`SELECT COUNT(*) FROM kv WHERE k='people|settings'`:      0,
				`SELECT COUNT(*) FROM backup_parts`:                      2,
				`SELECT COUNT(*) FROM media WHERE title='OnlyPlayed'`:    1,
			} {
				if got := rowsIn(t, db, q); got != want {
					t.Errorf("%s: %d, want %d", q, got, want)
				}
			}
			db.Close()
			wipeFile(filepath.Join(work, archiveDB))

			// Change everything after the backup: the play and its title go,
			// a new play, a new rating, a new playlist and collection.
			st.DB.Exec(`DELETE FROM plays`)
			st.DB.Exec(`DELETE FROM media WHERE id=?`, onlyID)
			addPlay(t, st, "AfterBackup")
			st.DB.Exec(`UPDATE ratings SET rating=3`)
			st.SaveList(ctx, &PlexList{ServerID: "srv", Kind: "playlist", Owner: "me", RatingKey: "501", Title: "New playlist"})
			st.SaveList(ctx, &PlexList{ServerID: "srv", Kind: "collection", RatingKey: "701", SectionID: "1", Title: "New collection"})
			st.SetKV(ctx, "people|settings", "changed")

			res, err := st.RestoreParts(ctx, part, func(string) {})
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(res.Parts, ",") != "history,playlists" || res.Rows == 0 {
				t.Fatalf("restored %+v", res)
			}
			for q, want := range map[string]int{
				// History and playlists are as they were in the backup...
				`SELECT COUNT(*) FROM plays`: 1,
				`SELECT COUNT(*) FROM plays p JOIN media m ON m.id=p.media_id WHERE m.title='OnlyPlayed'`: 1,
				`SELECT COUNT(*) FROM plex_lists WHERE kind='playlist'`:                                   1,
				`SELECT COUNT(*) FROM plex_lists WHERE kind='playlist' AND title='Old playlist'`:          1,
				// ...and everything else is untouched.
				`SELECT COUNT(*) FROM ratings WHERE rating=3`:                       1,
				`SELECT COUNT(*) FROM plex_lists WHERE kind='collection'`:           2,
				`SELECT COUNT(*) FROM kv WHERE k='people|settings' AND v='changed'`: 1,
				`SELECT COUNT(*) FROM media WHERE title='AfterBackup'`:              1,
				`SELECT COUNT(*) FROM pragma_table_list WHERE name='bt_media_map'`:  0,
				`SELECT COUNT(*) FROM pragma_database_list WHERE name='bk'`:         0,
			} {
				if got := rowsIn(t, st.DB, q); got != want {
					t.Errorf("%s: %d, want %d", q, got, want)
				}
			}
			var fk int
			rows, _ := st.DB.Query(`PRAGMA foreign_key_check`)
			for rows.Next() {
				fk++
			}
			rows.Close()
			if fk != 0 {
				t.Fatal("the restore left rows pointing nowhere")
			}

			// A full backup restored this way puts back every part, settings too.
			if _, err := st.RestoreParts(ctx, full, func(string) {}); err != nil {
				t.Fatal(err)
			}
			if rowsIn(t, st.DB, `SELECT COUNT(*) FROM kv WHERE k='people|settings' AND v='kept'`) != 1 ||
				rowsIn(t, st.DB, `SELECT COUNT(*) FROM ratings WHERE rating=8`) != 1 ||
				rowsIn(t, st.DB, `SELECT COUNT(*) FROM kv WHERE k='backup|parts'`) != 1 {
				t.Fatal("full restore should put settings and ratings back, and keep this server's backup choice")
			}
			if _, err := st.RestoreParts(ctx, "/elsewhere/x.db", func(string) {}); err == nil {
				t.Fatal("only this server's backups can be restored")
			}

			// Keeping one: the newest backup of everything always stays.
			time.Sleep(1100 * time.Millisecond)
			if _, err := st.Backup(ctx, 1); err != nil {
				t.Fatal(err)
			}
			left := st.Backups(ctx)
			if len(left) != 2 || left[1].Name != filepath.Base(full) || !left[0].Partial() {
				t.Fatalf("rotation kept %v", left)
			}
			if _, err := os.Stat(full); err != nil {
				t.Fatal("the full backup was rotated out")
			}
		})
	}
}

func TestPrivateFilesAreSealedWithEncryption(t *testing.T) {
	st := openEncrypted(t, t.TempDir(), writeKeyFile(t, 5))
	defer st.Close()
	if st.PrivateExt() != SealedExt {
		t.Fatal("an encrypted server seals its files")
	}
	p := filepath.Join(st.BackupsDir(), "playlists", "x.json"+st.PrivateExt())
	if err := st.WritePrivateFile(p, func(w io.Writer) error { _, err := io.WriteString(w, "SecretPlaylist"); return err }); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(p)
	if strings.Contains(string(raw), "SecretPlaylist") {
		t.Fatal("the file shows its contents")
	}
	var got string
	if err := st.ReadPrivateFile(p, func(r io.Reader) error { b, err := io.ReadAll(r); got = string(b); return err }); err != nil || got != "SecretPlaylist" {
		t.Fatalf("read back %q %v", got, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), "*.partial")); len(left) != 0 {
		t.Fatal("temp file left")
	}
}
