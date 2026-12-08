package web

import (
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

func TestCompressOlderBackupsButton(t *testing.T) {
	cfg := &config.Config{WebhookToken: "hook", WatchedPercent: 80, BackupKeep: 3, BackupEvery: "1 day"}
	_, c := addressServer(t, cfg)
	if strings.Contains(c.get("/health").Body.String(), "older backup") {
		t.Fatal("no older backups, so no compress button")
	}
	w := c.form("/health/backups/compress", url.Values{})
	if w.Code != 303 {
		t.Fatalf("compress: %d", w.Code)
	}
	if body := c.get("/health").Body.String(); !strings.Contains(body, "Nothing to compress") {
		t.Fatal("should say there was nothing to compress")
	}
}
