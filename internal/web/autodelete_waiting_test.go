package web

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A file still inside its wait is listed with when the wait ends, unticked,
// with its own Delete now, and the shared button is there to delete early.
func TestWaitingFilesOnThePreview(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log)
	due := time.Now().Add(40 * time.Minute).Unix()
	w := httptest.NewRecorder()
	s.render(w, "autodelete", M{"Previewed": true, "On": true, "Waiting": []core.DeleteCandidate{{
		Instance: "radarr", Kind: "movie", Title: "Jimmy's Heist", Item: "Jimmy's Heist", Key: "arr|radarr|movie|70",
		Users: []string{"Alex"}, LastWatch: due - 3600, DueAt: due}}, "NoLibrary": []string{"Severance", "The White Lotus"}})
	page := w.Body.String()
	for _, want := range []string{"whether or not its wait is over", `class="now-tick" name="key" value="arr|radarr|movie|70" form="delete-now" checked aria-label`,
		"when its wait ends", `id="delete-now"`, "Delete the ticked files now",
		"2 titles have no Plex play yet, so their libraries aren't known.", "Severance, The White Lotus"} {
		if !strings.Contains(page, want) {
			t.Errorf("page should contain %q", want)
		}
	}
	if strings.Contains(page, "Nothing is ready to delete.") {
		t.Error("a file inside its wait is still ready to delete")
	}
	if strings.Contains(page, "Permanently delete Jimmy's Heist") {
		t.Error("the title must be escaped inside the confirm script")
	}
}

// While the recorded-shows list is still loading, saving the DVR form keeps
// the shows already ticked.
func TestDVRFormKeepsShowsWhileLoading(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{AdminUser: "admin", WebhookToken: "hook", SessionTTL: time.Hour, WatchedPercent: 80}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log)
	w := httptest.NewRecorder()
	s.render(w, "autodelete", M{"DVR": core.DVRRules{Libraries: []string{"DVR"}, Shows: []string{"20", "31"}}, "DVRLoading": true, "HasPlex": true})
	page := w.Body.String()
	for _, want := range []string{"Still loading the recorded shows", `<input type="hidden" name="shows" value="20">`, `<input type="hidden" name="shows" value="31">`} {
		if !strings.Contains(page, want) {
			t.Errorf("page should contain %q", want)
		}
	}
}
