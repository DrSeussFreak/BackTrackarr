package web

import (
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

func TestSyncNamesServicesProperly(t *testing.T) {
	_, c := addressServer(t, &config.Config{WebhookToken: "hook", WatchedPercent: 80})
	if body := c.get("/sync").Body.String(); !strings.Contains(body, "Not set up: Floppy, Plex webhook relay, Simkl, Trakt.") {
		t.Error("services that aren't set up should show by their own names")
	}
}
