package core

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// fakeItem is one file or folder in the fake Drive.
type fakeItem struct {
	name, mime string
	parents    []string
	props      map[string]string
	created    int
}

// fakeDrive implements the parts of Google's API the app uses, including the
// query clauses it sends.
type fakeDrive struct {
	mu        sync.Mutex
	files     map[string][]byte
	items     map[string]*fakeItem
	order     []string
	trashed   map[string]bool
	session   []byte
	meta      fakeItem
	dropOnce  bool
	corrupt   bool
	sawScopes []string
	next      int
	made      []string // folders created, by name
	moves     int
}

var (
	qName    = regexp.MustCompile(`name='((?:[^'\\]|\\.)*)'`)
	qMime    = regexp.MustCompile(`mimeType='([^']*)'`)
	qParent  = regexp.MustCompile(`'([^']*)' in parents`)
	qProp    = regexp.MustCompile(`appProperties has \{ key='([^']*)' and value='([^']*)' \}`)
	qUnquote = strings.NewReplacer(`\'`, `'`, `\\`, `\`)
)

func (f *fakeDrive) add(id string, it fakeItem) {
	f.next++
	it.created = f.next
	f.items[id] = &it
}

func (f *fakeDrive) matches(id string, q string) bool {
	it := f.items[id]
	if strings.Contains(q, "trashed=false") && f.trashed[id] {
		return false
	}
	if m := qName.FindStringSubmatch(q); m != nil && qUnquote.Replace(m[1]) != it.name {
		return false
	}
	if m := qMime.FindStringSubmatch(q); m != nil && m[1] != it.mime {
		return false
	}
	if m := qParent.FindStringSubmatch(q); m != nil && !slices.Contains(it.parents, m[1]) {
		return false
	}
	if m := qProp.FindStringSubmatch(q); m != nil && it.props[m[1]] != m[2] {
		return false
	}
	return true
}

func (f *fakeDrive) handler(srv **httptest.Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := strings.TrimPrefix(r.URL.Path, "/drive/files/")
		switch {
		case r.URL.Path == "/device/code":
			r.ParseForm()
			f.sawScopes = append(f.sawScopes, r.Form.Get("scope"))
			json.NewEncoder(w).Encode(map[string]any{"device_code": "d", "user_code": "ABCD-EFGH", "verification_url": "https://google.test/device", "expires_in": 60, "interval": 1})
		case r.URL.Path == "/token":
			json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "refresh_token": "rt", "expires_in": 3600})
		case r.Header.Get("Authorization") != "Bearer at":
			http.Error(w, "no", http.StatusUnauthorized)
		case r.Method == http.MethodGet && r.URL.Path == "/drive/files":
			q := r.URL.Query()
			var ids []string
			for id := range f.items {
				if f.matches(id, q.Get("q")) {
					ids = append(ids, id)
				}
			}
			sort.Slice(ids, func(i, j int) bool { return f.items[ids[i]].created < f.items[ids[j]].created })
			if strings.Contains(q.Get("orderBy"), "desc") {
				slices.Reverse(ids)
			}
			if n, _ := strconv.Atoi(q.Get("pageSize")); n > 0 && len(ids) > n {
				ids = ids[:n]
			}
			out := []map[string]string{}
			for _, id := range ids {
				out = append(out, map[string]string{"id": id})
			}
			json.NewEncoder(w).Encode(map[string]any{"files": out})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/drive/files/"):
			it := f.items[id]
			if it == nil {
				http.NotFound(w, r)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"id": id, "trashed": f.trashed[id], "appProperties": it.props})
		case r.Method == http.MethodPost && r.URL.Path == "/drive/files":
			var b struct {
				Name    string            `json:"name"`
				Mime    string            `json:"mimeType"`
				Parents []string          `json:"parents"`
				Props   map[string]string `json:"appProperties"`
			}
			json.NewDecoder(r.Body).Decode(&b)
			if len(b.Parents) == 0 {
				b.Parents = []string{"root"}
			}
			id := "folder" + strconv.Itoa(len(f.made)+1)
			f.made = append(f.made, b.Name)
			f.add(id, fakeItem{name: b.Name, mime: b.Mime, parents: b.Parents, props: b.Props})
			json.NewEncoder(w).Encode(map[string]string{"id": id})
		case r.Method == http.MethodPatch:
			it := f.items[id]
			if it == nil {
				http.NotFound(w, r)
				return
			}
			q := r.URL.Query()
			if add, rm := q.Get("addParents"), q.Get("removeParents"); add != "" || rm != "" {
				it.parents = slices.DeleteFunc(it.parents, func(p string) bool { return p == rm })
				if add != "" {
					it.parents = append(it.parents, add)
				}
				f.moves++
			}
			var b struct {
				Trashed bool `json:"trashed"`
			}
			json.NewDecoder(r.Body).Decode(&b)
			if b.Trashed {
				f.trashed[id] = true
			}
			w.Write([]byte("{}"))
		case r.Method == http.MethodPost && r.URL.Path == "/upload/files":
			var m struct {
				Name    string            `json:"name"`
				Parents []string          `json:"parents"`
				Props   map[string]string `json:"appProperties"`
			}
			json.NewDecoder(r.Body).Decode(&m)
			f.meta = fakeItem{name: m.Name, mime: "application/octet-stream", parents: m.Parents, props: m.Props}
			f.session = nil
			w.Header().Set("Location", (*srv).URL+"/session")
		case r.Method == http.MethodPut && r.URL.Path == "/session":
			b, _ := io.ReadAll(r.Body)
			cr := r.Header.Get("Content-Range")
			total, _ := strconv.Atoi(cr[strings.LastIndexByte(cr, '/')+1:])
			if len(b) > 0 && f.dropOnce {
				f.dropOnce = false
				http.Error(w, "busy", http.StatusServiceUnavailable)
				return
			}
			f.session = append(f.session, b...)
			if len(f.session) < total {
				if len(f.session) > 0 {
					w.Header().Set("Range", fmt.Sprintf("bytes=0-%d", len(f.session)-1))
				}
				w.WriteHeader(http.StatusPermanentRedirect)
				return
			}
			body := append([]byte(nil), f.session...)
			if f.corrupt {
				body[0] ^= 1
			}
			id := "file" + strconv.Itoa(len(f.files)+1)
			f.files[id] = body
			f.order = append(f.order, id)
			f.add(id, f.meta)
			sum := md5.Sum(body)
			json.NewEncoder(w).Encode(map[string]string{"id": id, "md5Checksum": hex.EncodeToString(sum[:])})
		default:
			http.NotFound(w, r)
		}
	})
}

func driveEngine(t *testing.T) (*Engine, *store.Store, *fakeDrive) {
	t.Helper()
	f := &fakeDrive{files: map[string][]byte{}, items: map[string]*fakeItem{}, trashed: map[string]bool{}}
	var srv *httptest.Server
	srv = httptest.NewServer(f.handler(&srv))
	t.Cleanup(srv.Close)
	oa, api, up, wait := googleOAuth, driveAPI, driveUpload, driveBackoff
	googleOAuth, driveAPI, driveUpload, driveBackoff = srv.URL, srv.URL+"/drive", srv.URL+"/upload", time.Millisecond
	t.Cleanup(func() { googleOAuth, driveAPI, driveUpload, driveBackoff = oa, api, up, wait })

	key := filepath.Join(t.TempDir(), "k")
	if err := os.WriteFile(key, []byte(strings.Repeat("ab", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	enc, err := store.PrepareEncryption(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenWith(dir, enc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m := model.Media{Kind: model.Movie, Title: "SecretTitle", IDs: model.IDs{IMDB: "tt1"}}
	if err := st.UpsertMedia(context.Background(), &m); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{BackupKeep: 5, DriveClientID: "id", DriveClientSecret: "secret", DriveKeep: 2, DriveFolder: config.DefaultDriveFolder}
	return New(context.Background(), cfg, st, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil))), st, f
}

func connectDrive(t *testing.T, e *Engine) {
	t.Helper()
	if err := e.saveDriveToken(context.Background(), driveToken{Access: "at", Refresh: "rt", Expires: time.Now().Add(time.Hour).Unix()}); err != nil {
		t.Fatal(err)
	}
}

func TestDriveSignInUsesNarrowScope(t *testing.T) {
	e, _, f := driveEngine(t)
	a, err := e.DriveConnect(context.Background())
	if err != nil || a.UserCode != "ABCD-EFGH" {
		t.Fatalf("%+v %v", a, err)
	}
	for end := time.Now().Add(5 * time.Second); !e.DriveConnected(context.Background()) && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if !e.DriveConnected(context.Background()) || e.DrivePending() != nil {
		t.Fatal("sign-in didn't finish")
	}
	if len(f.sawScopes) != 1 || f.sawScopes[0] != driveScope {
		t.Fatalf("scopes %v", f.sawScopes)
	}
}

func TestDriveUploadIsEncryptedRetriesAndPrunes(t *testing.T) {
	e, st, f := driveEngine(t)
	connectDrive(t, e)
	ctx := context.Background()
	f.dropOnce = true
	for i := 0; i < 3; i++ {
		if err := e.BackupNow(ctx, func(string) {}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1100 * time.Millisecond) // backup names have one-second precision
	}
	if len(f.files) != 3 || !f.trashed["file1"] || f.trashed["file2"] || f.trashed["file3"] {
		t.Fatalf("files %d trashed %v", len(f.files), f.trashed)
	}
	local := st.EncryptedBackups()
	want, _ := os.ReadFile(local[len(local)-1])
	if !bytes.Equal(f.files["file3"], want) {
		t.Fatal("Drive's copy differs from the local backup")
	}
	if bytes.Contains(f.files["file3"], []byte("SecretTitle")) || bytes.Contains(f.files["file3"], []byte("SQLite format")) {
		t.Fatal("Google received readable data")
	}
	if s := e.DriveLastUpload(ctx); s.Err != "" || s.File == "" {
		t.Fatalf("%+v", s)
	}
}

func TestDriveRejectsBadCopyAndKeepsLocal(t *testing.T) {
	e, st, f := driveEngine(t)
	connectDrive(t, e)
	f.corrupt = true
	err := e.BackupNow(context.Background(), func(string) {})
	if err == nil || !strings.Contains(err.Error(), "didn't match") {
		t.Fatalf("err %v", err)
	}
	if !f.trashed["file1"] {
		t.Fatal("bad copy stayed in Drive")
	}
	if len(st.EncryptedBackups()) != 1 {
		t.Fatal("local backup missing")
	}
}

func TestDriveRefusesWithoutEncryption(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{DriveClientID: "id", DriveClientSecret: "secret"}
	e := New(context.Background(), cfg, st, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := e.DriveConnect(context.Background()); err == nil {
		t.Fatal("connected without encryption")
	}
	if err := e.UploadBackup(context.Background(), "plain.db.gz"); err == nil {
		t.Fatal("uploaded an unencrypted backup")
	}
}

func TestBackupSchedule(t *testing.T) {
	e, st, _ := driveEngine(t)
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	if got := e.nextBackup(ctx, now); got != 5*time.Minute {
		t.Fatalf("first backup in %v", got)
	}
	if err := os.MkdirAll(st.BackupsDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	last := func(ago time.Duration) {
		at := now.Add(-ago)
		if err := st.SetKV(ctx, backupLastKey, strconv.FormatInt(at.Unix(), 10)); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(st.BackupsDir(), "backtrackarr-"+at.Format("20060102-150405")+".btbak")
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(f, at, at); err != nil {
			t.Fatal(err)
		}
	}
	e.cfg.BackupEvery = "1 day" // the default
	last(4 * time.Hour)
	if got := e.nextBackup(ctx, now); got != 20*time.Hour {
		t.Fatalf("a restart must keep the schedule: %v", got)
	}
	e.cfg.BackupEvery = "6 hours"
	if got := e.nextBackup(ctx, now); got != 2*time.Hour {
		t.Fatalf("6 hours: %v", got)
	}
	// A saved time with no backup file behind it doesn't count: the newest
	// file is 4 hours old, so this 6-hourly backup is due in 2 hours, not 6.
	if err := st.SetKV(ctx, backupLastKey, strconv.FormatInt(now.Unix(), 10)); err != nil {
		t.Fatal(err)
	}
	if got := e.nextBackup(ctx, now); got != 2*time.Hour {
		t.Fatalf("the saved time ran ahead of the files: %v", got)
	}
	for _, b := range st.Backups(ctx) {
		os.Remove(b.Path)
	}
	if got := e.nextBackup(ctx, now); got != 5*time.Minute {
		t.Fatalf("no backup file at all: %v", got)
	}
	last(30 * 24 * time.Hour)
	if got := e.nextBackup(ctx, now); got != 5*time.Minute {
		t.Fatalf("overdue: %v", got)
	}
	e.cfg.BackupEvery = "nonsense"
	if got := e.cfg.BackupInterval(); got != 24*time.Hour {
		t.Fatalf("unknown value: %v", got)
	}
	e.cfg.BackupEvery = "1 day"
	if err := e.BackupNow(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if !e.backupSaved(ctx) {
		t.Fatal("backup time not recorded")
	}
}

// folder adds a folder to the fake Drive, as another app or an old version
// of this one made it.
func (f *fakeDrive) folder(id, name, parent string, mine bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var props map[string]string
	if mine {
		props = map[string]string{driveMark: "folder"}
	}
	f.add(id, fakeItem{name: name, mime: driveFolderType, parents: []string{parent}, props: props})
}

func (f *fakeDrive) backup(id, parent string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[id] = []byte(id)
	f.order = append(f.order, id)
	f.add(id, fakeItem{name: id + ".btbak", parents: []string{parent}, props: map[string]string{driveMark: "backup"}})
}

func (f *fakeDrive) parentOf(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.items[id].parents, ",")
}

func TestDrivePathSplits(t *testing.T) {
	for in, want := range map[string]string{
		"App Backups/BackTrackarr":      "App Backups|BackTrackarr",
		" /App Backups / BackTrackarr/": "App Backups|BackTrackarr",
		"Solo":                          "Solo",
		"":                              "App Backups|BackTrackarr",
		" / ":                           "App Backups|BackTrackarr",
	} {
		if got := strings.Join(drivePath(in), "|"); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestDriveFolderMakesNestedPath(t *testing.T) {
	e, _, f := driveEngine(t)
	connectDrive(t, e)
	ctx := context.Background()
	id, err := e.driveFolder(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.made, "|") != "App Backups|BackTrackarr" {
		t.Fatalf("made %v", f.made)
	}
	if id != "folder2" || f.parentOf("folder2") != "folder1" || f.parentOf("folder1") != "root" {
		t.Fatalf("id %s, parents %s / %s", id, f.parentOf("folder2"), f.parentOf("folder1"))
	}
	if f.items["folder1"].props[driveMark] != "folder" || f.items["folder2"].props[driveMark] != "folder" {
		t.Fatal("folders this app made must be marked")
	}
	// Cached: a second call makes nothing.
	if again, err := e.driveFolder(ctx); err != nil || again != id || len(f.made) != 2 {
		t.Fatalf("%s %v %v", again, err, f.made)
	}
}

func TestDriveFolderReusesSharedParent(t *testing.T) {
	e, _, f := driveEngine(t)
	connectDrive(t, e)
	// Made by another app: not marked. A same-named folder elsewhere is ignored.
	f.folder("shared", "App Backups", "root", false)
	f.folder("elsewhere", "BackTrackarr", "root", true)
	id, err := e.driveFolder(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.made, "|") != "BackTrackarr" || f.parentOf(id) != "shared" {
		t.Fatalf("made %v under %s", f.made, f.parentOf(id))
	}
	if f.trashed["shared"] || f.trashed["elsewhere"] {
		t.Fatal("trashed a folder it shouldn't touch")
	}
}

func TestDriveFolderMovesOldBackups(t *testing.T) {
	e, st, f := driveEngine(t)
	connectDrive(t, e)
	ctx := context.Background()
	// The bug: a top-level folder literally named "App Backups/BackTrackarr",
	// cached as the folder to use, plus the even older default folder.
	f.folder("literal", "App Backups/BackTrackarr", "root", true)
	f.backup("b1", "literal")
	f.backup("b2", "literal")
	f.folder("legacy", "BackTrackarr Backups", "root", true)
	f.backup("b3", "legacy")
	// A folder the owner made with an old name keeps their own file.
	f.folder("theirs", "BackTrackarr Backups", "root", false)
	f.backup("b4", "theirs")
	f.mu.Lock()
	f.add("note", fakeItem{name: "note.txt", parents: []string{"theirs"}})
	f.mu.Unlock()
	if err := st.SetKV(ctx, driveFolderKey, "literal"); err != nil {
		t.Fatal(err)
	}

	id, err := e.driveFolder(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []string{"b1", "b2", "b3"} {
		if f.parentOf(b) != id || f.trashed[b] {
			t.Fatalf("%s is in %s, want %s", b, f.parentOf(b), id)
		}
	}
	if f.parentOf("b4") != "theirs" || f.parentOf("note") != "theirs" || f.trashed["theirs"] {
		t.Fatal("touched a folder this app didn't make")
	}
	if !f.trashed["literal"] || !f.trashed["legacy"] {
		t.Fatal("empty old folders this app made should go to the trash")
	}
	if v, _ := st.GetKV(ctx, driveFolderKey); v != id {
		t.Fatalf("cached %q", v)
	}
	moves := f.moves
	if _, err := e.driveFolder(ctx); err != nil || f.moves != moves {
		t.Fatalf("moved again: %v", err)
	}
	// A backup then counts the moved ones toward the keep limit.
	if err := e.BackupNow(ctx, func(string) {}); err != nil {
		t.Fatal(err)
	}
	var live int
	for _, b := range []string{"b1", "b2", "b3", "file1"} {
		if !f.trashed[b] {
			live++
		}
	}
	if live != 2 || f.trashed["file1"] {
		t.Fatalf("kept %d, trashed %v", live, f.trashed)
	}
}

func TestDriveMigrationKeepsNonEmptyFolder(t *testing.T) {
	e, st, f := driveEngine(t)
	connectDrive(t, e)
	ctx := context.Background()
	f.folder("old", "BackTrackarr Backups", "root", true)
	f.backup("b1", "old")
	f.mu.Lock()
	f.add("mine", fakeItem{name: "keep me.txt", parents: []string{"old"}})
	f.mu.Unlock()
	// A cached folder that no longer exists is skipped, not an error.
	if err := st.SetKV(ctx, driveFolderKey, "gone"); err != nil {
		t.Fatal(err)
	}
	id, err := e.driveFolder(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if f.parentOf("b1") != id || f.parentOf("mine") != "old" || f.trashed["old"] {
		t.Fatal("a folder with something left in it must stay")
	}
}

// The owner moved BackTrackarr's folder into an "App Backups" another app
// made, which drive.file can't see: it is used where it is, and no second
// "App Backups" is made, even after reconnecting forgot the folder.
func TestDriveFolderUsesOwnFolderMovedIntoHiddenParent(t *testing.T) {
	e, st, f := driveEngine(t)
	connectDrive(t, e)
	ctx := context.Background()
	f.folder("old-top", "BackTrackarr", "root", true) // ignored: at the top of My Drive
	f.folder("moved", "BackTrackarr", "real-app-backups", true)
	_ = st.SetKV(ctx, driveFolderKey, "") // as after reconnecting
	id, err := e.driveFolder(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id != "moved" || len(f.made) != 0 {
		t.Fatalf("used %s, made %v", id, f.made)
	}
	if f.parentOf("moved") != "real-app-backups" {
		t.Fatal("the moved folder must stay where the owner put it")
	}
}
