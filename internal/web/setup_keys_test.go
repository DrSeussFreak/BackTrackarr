package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestSetupConnectsWithAKeyFromTheConfigFolder(t *testing.T) {
	config.SetOverrides(nil)
	t.Cleanup(func() { config.SetOverrides(nil) })
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "key-from-file" {
			http.Error(w, "auth", 401)
			return
		}
		io.WriteString(w, `{"instanceName":"Sonarr","appName":"Sonarr"}`)
	}))
	defer fake.Close()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sonarr"), 0o755)
	os.WriteFile(filepath.Join(dir, "sonarr", "config.xml"), []byte(`<Config><Port>8989</Port><ApiKey>key-from-file</ApiKey><InstanceName>Sonarr</InstanceName></Config>`), 0o600)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &config.Config{AppConfigDir: dir}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log).Handler()
	post := func(f url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/setup/app", strings.NewReader(f.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	// Without asking for it, an empty key is still an empty key.
	if w := post(url.Values{"kind": {"sonarr"}, "url": {fake.URL}}); w.Code != 400 || !strings.Contains(w.Body.String(), "Paste the key first") {
		t.Fatalf("no key, no auto: %d %s", w.Code, w.Body)
	}
	w := post(url.Values{"kind": {"sonarr"}, "url": {fake.URL}, "auto": {"1"}})
	if w.Code != 200 {
		t.Fatalf("auto connect: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "key-from-file") {
		t.Fatal("the key must not be sent back to the browser")
	}
	m, _ := st.Settings(context.Background())
	if m["SONARR_URL"] != fake.URL || m["SONARR_API_KEY"] != "key-from-file" {
		t.Fatalf("saved: %v", m)
	}
	// No file for this kind: it says to paste, and saves nothing.
	if w := post(url.Values{"kind": {"radarr"}, "url": {fake.URL}, "auto": {"1"}}); w.Code != 400 {
		t.Fatalf("no key on file: %d %s", w.Code, w.Body)
	}
}
