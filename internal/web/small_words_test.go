package web

import (
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

func TestSyncNamesServicesProperly(t *testing.T) {
	_, c := addressServer(t, &config.Config{WebhookToken: "hook", WatchedPercent: 80})
	if body := c.get("/sync").Body.String(); !strings.Contains(body, "Not set up: Floppy, Plex webhook relay, Simkl, Trakt.") {
		t.Error("services that aren't set up should show by their own names")
	}
}

func TestJobTimeHasItsDate(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.Local)
	if got := jobTime(now.Add(-time.Hour), now); got != "08:00:00" {
		t.Errorf("today: %q", got)
	}
	if got := jobTime(now.Add(-24*time.Hour), now); got != "Dec 26, 09:00" {
		t.Errorf("yesterday: %q", got)
	}
}

// A placeholder vanishes on typing and isn't a name, so every search box and
// menu needs one of its own.
func TestFieldsHaveNames(t *testing.T) {
	_, c := addressServer(t, &config.Config{WebhookToken: "hook", WatchedPercent: 80})
	for path, want := range map[string]string{"/history": `name="q" aria-label="Search titles"`, "/library": `name="q" aria-label="Search the library"`,
		"/comics": `name="q" aria-label="Search"`, "/streaming": `name="file" aria-label="Files to import"`} {
		if body := c.get(path).Body.String(); !strings.Contains(body, want) {
			t.Errorf("%s is missing %s", path, want)
		}
	}
}
