package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Remove clears every place an app is set, and only that app.
func TestRemoveConnectedApp(t *testing.T) {
	t.Setenv("CROSSWATCH_TOKEN", "from-the-stack") // must not come back on its own
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	relay := "http://localhost:8787/webhook/plexwatcher?token=secret1"
	other := "http://localhost:9000/hook?token=secret2"
	saved := map[string]string{"CROSSWATCH_URL": "http://localhost:8787", "RELAY_URLS": relay + ", " + other,
		"TAUTULLI_URL": "http://localhost:8181", "TAUTULLI_API_KEY": "secret3", "PLEX_URL": "http://localhost:32400", "PLEX_TOKEN": "secret4"}
	if err := st.SaveSettings(ctx, saved, nil); err != nil {
		t.Fatal(err)
	}
	config.SetOverrides(saved)
	t.Cleanup(func() { config.SetOverrides(nil) })
	cfg := &config.Config{RelayURLs: []string{relay, other}}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, st, core.New(ctx, cfg, st, nil, nil, log), log)
	h := s.Handler()
	call := func(method, path string, form url.Values) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Body.String()
	}
	apps := func() map[string]config.Connected {
		out := map[string]config.Connected{}
		for _, c := range config.ConnectedApps() {
			out[c.Name] = c
		}
		return out
	}

	page := call(http.MethodGet, "/settings", nil)
	for _, want := range []string{"Connected apps", `data-uses="CrossWatch address, CrossWatch API token, Plex webhook relay to localhost:8787"`,
		"Plex webhook relay to localhost:9000", `data-key="CROSSWATCH_URL" data-type="url" data-app="CrossWatch"`, `<option value="Tautulli">`, `data-app="BackTrackarr"`} {
		if !strings.Contains(page, want) {
			t.Errorf("settings should contain %q", want)
		}
	}
	if strings.Contains(page, "secret") && (strings.Contains(page, "secret1") || strings.Contains(page, "secret2") || strings.Contains(page, "secret3")) {
		t.Error("a token is shown on the page")
	}
	if !apps()["Plex"].Fixed {
		t.Error("Plex is listed, without Remove")
	}

	for _, name := range []string{"relay-1", "relay-2"} {
		if err := st.Enqueue(ctx, name, "watched", model.Event{Action: model.ActWatched}); err != nil {
			t.Fatal(err)
		}
	}
	call(http.MethodPost, "/settings/apps/remove", url.Values{"app": {"plex"}})
	call(http.MethodPost, "/settings/apps/remove", url.Values{"app": {"crosswatch"}})
	got, _ := st.Settings(ctx)
	if _, ok := got["CROSSWATCH_URL"]; ok {
		t.Errorf("the address is still saved")
	}
	if v, ok := got["CROSSWATCH_TOKEN"]; !ok || v != "" {
		t.Errorf("a token from the environment must be covered with a blank, got %q %v", v, ok)
	}
	if got["RELAY_URLS"] != ","+other {
		t.Errorf("only CrossWatch's relay goes, and the other keeps its place: %q", got["RELAY_URLS"])
	}
	if got["PLEX_TOKEN"] != "secret4" || got["TAUTULLI_API_KEY"] != "secret3" {
		t.Errorf("another app's settings changed")
	}
	if _, still := apps()["CrossWatch"]; still {
		t.Error("CrossWatch is still listed")
	}

	// After the reload the other relay is still relay-2, and what was queued
	// for CrossWatch is dropped rather than sent elsewhere.
	fresh := config.Load()
	var names []string
	for _, sk := range sinks.Build(fresh, st) {
		names = append(names, sk.Name())
	}
	if strings.Join(names, " ") != "relay-2" {
		t.Fatalf("services after removing: %v", names)
	}
	if err := st.DropOrphanSends(ctx, names); err != nil {
		t.Fatal(err)
	}
	if row, _ := st.NextOutbox(ctx, "relay-1"); row != nil {
		t.Error("a send for the removed relay is still queued")
	}
	if row, _ := st.NextOutbox(ctx, "relay-2"); row == nil {
		t.Error("the other relay lost its queued send")
	}

	// The last relay goes by its own entry.
	call(http.MethodPost, "/settings/apps/remove", url.Values{"app": {apps()["Plex webhook relay to localhost:9000"].ID}})
	if got, _ := st.Settings(ctx); got["RELAY_URLS"] != "" {
		t.Errorf("the last relay should be gone: %q", got["RELAY_URLS"])
	}
}

// A server's own label shows only when it says something new.
func TestConnectedAppNames(t *testing.T) {
	config.SetOverrides(map[string]string{"SONARR_URL": "http://localhost:8989", "SONARR_NAME": "sonarr",
		"RADARR_URL": "http://localhost:7878", "RADARR_NAME": "radarr-4k", "RADARR_2_URL": "http://localhost:7879", "RADARR_2_NAME": "radarr-2"})
	t.Cleanup(func() { config.SetOverrides(nil) })
	var got []string
	for _, c := range config.ConnectedApps() {
		got = append(got, c.Name)
	}
	if s := strings.Join(got, ", "); s != "Sonarr, Radarr (radarr-4k), Radarr 2" {
		t.Errorf("names: %s", s)
	}
}

// Every setting names the app it is for.
func TestEverySettingNamesItsApp(t *testing.T) {
	for _, a := range config.Apps() {
		for _, k := range a.Keys {
			if _, ok := config.Lookup(k); !ok {
				t.Errorf("%s lists %s, which isn't a setting", a.Name, k)
			}
		}
	}
	for key, want := range map[string]string{"CROSSWATCH_TOKEN": "CrossWatch", "TRAKT_CLIENT_ID": "Trakt", "RADARR_2_ROOT_FOLDER": "Radarr 2",
		"SONARR_URL": "Sonarr", "TZ": config.OwnSetting, "TRACKER_PULL_MINUTES": "Trakt and Simkl"} {
		if got := config.AppName(key); got != want {
			t.Errorf("%s is for %q, want %q", key, got, want)
		}
	}
	for _, s := range config.Settings() {
		if (s.Type == "secret" || s.Type == "url") && config.AppName(s.Key) == config.OwnSetting &&
			s.Key != "WEBHOOK_TOKEN" && s.Key != "BASE_URL" && s.Key != "PRIVATE_URL" {
			t.Errorf("%s belongs to an app, but none is named", s.Key)
		}
	}
}
