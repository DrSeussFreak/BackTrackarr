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
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func addressServer(t *testing.T, cfg *config.Config) (http.Handler, *client) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log).Handler()
	return h, newClient(t, h, "10.0.0.9")
}

func TestWebhookLinksUseThePrivateAddress(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", BaseURL: "https://public.example.com", PrivateURL: "http://bt:8787", WatchedPercent: 80}
	_, c := addressServer(t, cfg)
	body := c.get("/import").Body.String()
	for _, want := range []string{"http://bt:8787/webhook/plex/hook", "http://bt:8787/webhook/jellyfin/hook", "https://public.example.com/api/scrobble/hook"} {
		if !strings.Contains(body, want) {
			t.Errorf("import page should show %s", want)
		}
	}
	if body := c.get("/sync").Body.String(); !strings.Contains(body, "http://bt:8787/webhook/plex/hook") {
		t.Error("sync page should show the private Plex webhook")
	}
	setup := c.get("/setup").Body.String()
	if !strings.Contains(setup, `name="PRIVATE_URL" id="private-url" value="http://bt:8787"`) || !strings.Contains(setup, `name="BASE_URL" value="https://public.example.com"`) {
		t.Error("setup should show both addresses")
	}
	if strings.Contains(setup, "not saved yet") {
		t.Error("a saved private address isn't a suggestion")
	}

	// Without a private address, links fall back to the public one and Setup suggests one.
	cfg2 := &config.Config{WebhookToken: "hook", BaseURL: "https://public.example.com", WatchedPercent: 80}
	_, c2 := addressServer(t, cfg2)
	if body := c2.get("/import").Body.String(); !strings.Contains(body, "https://public.example.com/webhook/plex/hook") {
		t.Error("no private address: links use the public one")
	}
	if setup := c2.get("/setup").Body.String(); !strings.Contains(setup, `value="http://`+testHost+`"`) || !strings.Contains(setup, "not saved yet") {
		t.Error("setup should suggest the address the site was opened at")
	}
}

func TestPrivateAddressTest(t *testing.T) {
	h, c := addressServer(t, &config.Config{WebhookToken: "hook", WatchedPercent: 80})
	self := httptest.NewServer(h)
	defer self.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer other.Close()
	test := func(addr string) *httptest.ResponseRecorder {
		return c.form("/setup/address/test", url.Values{"url": {addr}})
	}
	if w := test(self.URL + "/"); w.Code != 200 {
		t.Fatalf("this app's own address should pass: %d %s", w.Code, w.Body)
	}
	if w := test(other.URL); w.Code != 400 || !strings.Contains(w.Body.String(), "isn't this BackTrackarr") {
		t.Fatalf("another server must not pass: %d %s", w.Code, w.Body)
	}
	if w := test("http://127.0.0.1:1"); w.Code != 400 || !strings.Contains(w.Body.String(), "Nothing answered") {
		t.Fatalf("a dead address: %d %s", w.Code, w.Body)
	}
	if w := test("ftp://x"); w.Code != 400 {
		t.Fatalf("only http and https: %d", w.Code)
	}
}

func TestArrWebhookRoute(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80, Arr: []config.ArrInstance{{Kind: "sonarr", Name: "sonarr", URL: "http://127.0.0.1:1", APIKey: "k"}}}
	_, c := addressServer(t, cfg)
	if w := c.json("/webhook/arr/sonarr/wrong", map[string]string{"eventType": "Test"}); w.Code != 404 {
		t.Fatalf("a wrong token must look like nothing is there: %d", w.Code)
	}
	if w := c.json("/webhook/arr/sonarr/hook", map[string]string{"eventType": "Test"}); w.Code != 200 || !strings.Contains(w.Body.String(), "test received") {
		t.Fatalf("test event: %d %s", w.Code, w.Body)
	}
	if w := c.json("/webhook/arr/other/hook", map[string]string{"eventType": "Test"}); w.Code != 400 {
		t.Fatalf("unknown instance: %d", w.Code)
	}
	// Setup lists the instance with the address to paste, even when it can't be reached.
	w := c.get("/setup/arr/hooks")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"error"`) || !strings.Contains(w.Body.String(), "/webhook/arr/sonarr/hook") {
		t.Fatalf("hook list: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(c.get("/setup").Body.String(), "Instant updates from Sonarr and Radarr") {
		t.Error("setup should offer instant updates when an instance is connected")
	}
}
