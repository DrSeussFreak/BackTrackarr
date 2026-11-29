package web

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestAutoDeletePageControls(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.5")
	body := c.get("/autodelete?preview=1").Body.String()
	for _, want := range []string{`name="delay_hours" min="0" value="24"`, `name="tag" value="autodelete"`, "Plex DVR recordings", "Nothing is ready to delete"} {
		if !strings.Contains(body, want) {
			t.Errorf("auto-delete page should contain %q", want)
		}
	}
	// Saving keeps the wait and the tag, and never turns the switch on by itself.
	if w := c.form("/autodelete/settings", url.Values{"delay_hours": {"6"}, "tag": {"cleanup"}, "tag_users": {"sam"}}); w.Code != 303 {
		t.Fatalf("settings: %d", w.Code)
	}
	body = c.get("/autodelete").Body.String()
	if !strings.Contains(body, `value="6"`) || !strings.Contains(body, `name="tag" value="cleanup"`) || !strings.Contains(body, "Auto-delete is off") {
		t.Errorf("saved settings should show:\n%s", body)
	}
	// Keep, then allow again.
	if w := c.form("/autodelete/keep", url.Values{"key": {"arr|sonarr|series|10"}, "source": {"sonarr"}, "title": {"Andor"}, "item": {"S01E01"}}); w.Code != 303 {
		t.Fatalf("keep: %d", w.Code)
	}
	if body := c.get("/autodelete?preview=1").Body.String(); !strings.Contains(body, "Allow deleting again") || !strings.Contains(body, "Andor") {
		t.Error("the kept file should be listed")
	}
	if w := c.form("/autodelete/keep", url.Values{"key": {"something-else"}, "title": {"x"}}); w.Code != 303 {
		t.Fatalf("bad key: %d", w.Code)
	}
	if p, _ := st.PendingDeletes(context.Background()); len(p) != 1 {
		t.Fatalf("an unknown key must not be stored: %+v", p)
	}
	c.form("/autodelete/keep", url.Values{"key": {"arr|sonarr|series|10"}, "allow": {"1"}})
	if p, _ := st.PendingDeletes(context.Background()); len(p) != 0 {
		t.Fatalf("allowed again: %+v", p)
	}
}
