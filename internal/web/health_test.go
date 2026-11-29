package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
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
