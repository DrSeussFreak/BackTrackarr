package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestBackupPartsOnHealthPage(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.9")
	ctx := context.Background()
	if body := c.get("/health").Body.String(); !strings.Contains(body, `What to back up <span class="muted small">Everything</span>`) {
		t.Fatal("everything should be the default choice")
	}
	c.form("/health/backups/parts", url.Values{"what": {"some"}, "part": {"ratings", "history"}})
	if got := strings.Join(st.BackupPartsChoice(ctx), ","); got != "history,ratings" {
		t.Fatalf("choice saved as %q", got)
	}
	if _, err := st.Backup(ctx, 7); err != nil {
		t.Fatal(err)
	}
	body := c.get("/health").Body.String()
	for _, want := range []string{`What to back up <span class="muted small">History, ratings</span>`, "<b>Only:</b> History, ratings", "Put back these parts", `value="history" checked`} {
		if !strings.Contains(body, want) {
			t.Errorf("health page is missing %q", want)
		}
	}
	c.form("/health/backups/parts", url.Values{"what": {"all"}, "part": {"ratings"}})
	if st.BackupPartsChoice(ctx) != nil {
		t.Fatal("Everything should clear the choice")
	}
	if w := c.form("/health/backups/restore-parts", url.Values{"name": {"../nope.db"}}); w.Code >= 400 {
		t.Fatalf("an unknown backup should be refused politely: %d", w.Code)
	}
}

func TestRestorePageListsPlaylistBackups(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.9")
	ctx := context.Background()
	for _, l := range []*store.PlexList{
		{ServerID: "srv", Kind: "playlist", Owner: "alice", RatingKey: "500", Title: "Heist night", Items: []store.ListItem{{Title: "Heat", Type: "movie"}}},
		{ServerID: "srv", Kind: "playlist", Owner: "bob", RatingKey: "501", Title: "Unwatched 90s", Smart: true, Content: "library://x/directory/%2Flibrary%2Fsections%2F1%2Fall"},
	} {
		if _, err := st.SaveList(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	if body := c.get("/library/restore").Body.String(); !strings.Contains(body, "No playlists backups yet") {
		t.Fatal("with no saves yet, the page should say so")
	}
	// Load a file: it is kept and its playlists listed by owner.
	file := c.get("/library/playlists/backup").Body.Bytes()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "playlists.json")
	fw.Write(file)
	mw.Close()
	c.do("POST", "/library/restore/playlists-file", &buf, map[string]string{"Content-Type": mw.FormDataContentType()})
	body := c.get("/library/restore").Body.String()
	for _, want := range []string{"(loaded file)", "<h3>alice</h3>", "<h3>bob</h3>", "Heist night", "Unwatched 90s", ">smart<",
		"Restore all missing for alice", "Restore all missing", "writing to Plex is off"} {
		if !strings.Contains(body, want) {
			t.Errorf("restore page is missing %q", want)
		}
	}
	// With writes off, a restore says so plainly and does nothing.
	c.form("/library/restore/from-backup", url.Values{"pb": {"playlists-x.json"}, "i": {"0"}})
	if body := c.get("/library/restore").Body.String(); !strings.Contains(body, "Nothing was restored: writing to Plex is off") {
		t.Fatal("a restore with writes off should say why nothing happened")
	}
}
