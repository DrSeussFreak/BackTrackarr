package web

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

func TestHealthPage(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80, BackupKeep: 3, BackupEvery: "1 day"}
	_, c := addressServer(t, cfg)
	body := c.get("/health").Body.String()
	for _, want := range []string{"Not checked yet", "No backups yet", "Encryption is off"} {
		if !strings.Contains(body, want) {
			t.Errorf("empty health page should say %q", want)
		}
	}
	if w := c.form("/backup", url.Values{}); w.Code != 303 {
		t.Fatalf("backup: %d", w.Code)
	}
	if w := c.form("/health/check", url.Values{}); w.Code != 303 {
		t.Fatalf("check: %d", w.Code)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		body = c.get("/health").Body.String()
		if strings.Contains(body, "Healthy") && strings.Contains(body, "✓ Passed") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("health page never showed a passed check:\n%s", body)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(body, "Not encrypted") || !strings.Contains(body, ".db") {
		t.Error("the backup should be listed with its format")
	}
	if !strings.Contains(body, "only on this server") {
		t.Error("without Google Drive, Health should say the backups are only here")
	}
	if strings.Contains(body, `role="alert"`) {
		t.Error("nothing is wrong, so no alert")
	}
	// Standard backups need encryption.
	if w := c.form("/health/standard", url.Values{"recovery": {"AAAA-BBBB"}}); w.Code != 303 {
		t.Fatalf("standard: %d", w.Code)
	}
	if body := c.get("/health").Body.String(); !strings.Contains(body, "Not turned on") {
		t.Error("turning on standard backups without encryption should explain why not")
	}
	_ = context.Background()
}

func TestHealthPageSaysWhenChecksAreMissing(t *testing.T) {
	_, h, st := newCardServer(t, &config.Config{WebhookToken: "hook", WatchedPercent: 80})
	c := newClient(t, h, "10.0.0.9")
	page := func(at time.Time, from int64) string {
		b, _ := json.Marshal(core.HealthReport{At: at.Unix(), DeepFrom: from})
		if err := st.SetKV(context.Background(), "health|report", string(b)); err != nil {
			t.Fatal(err)
		}
		return c.get("/health").Body.String()
	}
	const late, cut = "No check since then", "was cut off before it finished"
	now := time.Now()
	if b := page(now.Add(-20*time.Hour), 0); strings.Contains(b, late) || strings.Contains(b, cut) {
		t.Error("last night's check needs no warning")
	}
	if b := page(now.AddDate(0, 0, -4), 0); !strings.Contains(b, late) {
		t.Error("four nights without a check must show")
	}
	if b := page(now.Add(-time.Hour), now.Add(-time.Hour).Unix()); !strings.Contains(b, cut) {
		t.Error("a cut-off weekly check must show")
	}
}

// Health says when the backups are in Google Drive too, and when the last
// copy there failed; and a backup started there stays there.
func TestHealthSaysWhereBackupsAre(t *testing.T) {
	ctx := context.Background()
	_, h, st := newCardServer(t, &config.Config{WebhookToken: "hook", WatchedPercent: 80, BackupKeep: 3, BackupEvery: "1 day"})
	if _, err := st.Backup(ctx, 3); err != nil {
		t.Fatal(err)
	}
	st.SetKV(ctx, "gdrive|token", `{"refresh_token":"x"}`)
	page := func(status string) string {
		st.SetKV(ctx, "gdrive|status", status)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/health", nil))
		return w.Body.String()
	}
	if b := page(`{"at":1798400000,"file":"backtrackarr-1.btbak"}`); !strings.Contains(b, "Also in Google Drive") || !strings.Contains(b, "backtrackarr-1.btbak") || strings.Contains(b, "only on this server") {
		t.Error("a verified copy in Drive should show")
	}
	if b := page(`{"at":1798400000,"file":"backtrackarr-1.btbak","err":"Drive is full"}`); !strings.Contains(b, "failed") || !strings.Contains(b, "Drive is full") || strings.Contains(b, "Also in Google Drive") {
		t.Error("a failed copy should show its reason")
	}
	st.SetKV(ctx, "gdrive|token", "") // so nothing below reaches for Google
	for from, want := range map[string]string{"/health": "/health", "/encryption": "/encryption", "/sync": "/sync", "/other": "/sync"} {
		r := httptest.NewRequest("POST", "/backup", nil)
		r.Header.Set("Referer", "http://example.com"+from)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if to := w.Header().Get("Location"); to != want {
			t.Errorf("a backup from %s went to %q (%d)", from, to, w.Code)
		}
	}
}
