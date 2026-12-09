package web

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The Dangerous page shows what a purge would erase, does nothing without
// the typed confirmation, and with it backs up first and then erases.
func TestDangerousPurge(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", SessionTTL: time.Hour, WatchedPercent: 80, BackupKeep: 3}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	h := New(cfg, st, eng, log).Handler()
	ctx := context.Background()
	m := model.Media{Kind: model.Movie, Title: "Heat", Year: 1995}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	st.RecordPlay(ctx, m.ID, "sam", time.Now().Add(-48*time.Hour), "test", "", false)
	st.RecordPlay(ctx, m.ID, "kim", time.Now().Add(-time.Hour), "test", "", false)
	plays := func() int {
		var n int
		st.DB.QueryRow(`SELECT COUNT(*) FROM plays`).Scan(&n)
		return n
	}
	c := newClient(t, h, "10.0.4.11")

	if body := c.get("/settings").Body.String(); !strings.Contains(body, "Dangerous") || !strings.Contains(body, "/settings/dangerous") {
		t.Fatal("Settings doesn't link the Dangerous section")
	}
	page := c.get("/settings/dangerous?preview=purge&who=some&user=sam&section=history").Body.String()
	if !strings.Contains(page, "⚠ Dangerous") || !strings.Contains(page, "Purge now") || !strings.Contains(page, "1 rows") {
		t.Fatalf("preview doesn't show the count and the confirm step:\n%s", page)
	}
	form := url.Values{"who": {"some"}, "user": {"sam"}, "section": {"history"}, "confirm": {"purge"}}
	c.form("/settings/dangerous/purge", form)
	eng.Jobs.Wait(10 * time.Second)
	if n := plays(); n != 2 {
		t.Fatalf("a wrong confirmation erased plays: %d left", n)
	}
	form.Set("confirm", "PURGE")
	c.form("/settings/dangerous/purge", form)
	eng.Jobs.Wait(10 * time.Second)
	if n := plays(); n != 1 {
		t.Fatalf("%d plays left, want kim's 1", n)
	}
	if len(st.Backups(ctx)) == 0 {
		t.Error("no backup was made before the purge")
	}
	if d := c.get("/settings/dangerous?preview=dedupe&who=everyone&window=1h").Body.String(); !strings.Contains(d, "No duplicate plays") {
		t.Errorf("dedupe preview with none:\n%s", d)
	}
}
