package web

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Health offers to remove duplicate copies once there are copies, and the
// button leaves the different ones.
func TestHealthRemovesDuplicateCopies(t *testing.T) {
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", DataDir: t.TempDir()}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log).Handler()
	c := newClient(t, h, "10.0.4.9")
	if strings.Contains(c.get("/health").Body.String(), "Remove duplicate copies") {
		t.Error("offered with nothing kept")
	}
	ctx := context.Background()
	for _, title := range []string{"One", "Two", "Three"} {
		if _, err := st.SaveItem(ctx, &store.PlexItem{ServerID: "s", RatingKey: "1", Type: "movie", Title: title, Data: []byte(fmt.Sprintf(`{"title":%q}`, title))}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB.Exec(`UPDATE plex_versions SET captured_at=id*10`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.Exec(`INSERT INTO plex_versions(kind,ref_id,captured_at,hash,data) SELECT kind,ref_id,captured_at+1,hash,data FROM plex_versions`); err != nil {
		t.Fatal(err)
	}
	if body := c.get("/health").Body.String(); !strings.Contains(body, "4 earlier copies") {
		t.Error("the page doesn't say how many are kept")
	}
	c.form("/health/versions/tidy", url.Values{})
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		n, err := st.VersionCount(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n == 2 {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("%d copies left, want 2", n)
		}
	}
}
