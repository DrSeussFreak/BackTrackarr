package web

import (
	"net/url"
	"strings"
	"testing"
)

func TestDeleteNowAsksForTickedFiles(t *testing.T) {
	h, _ := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	page := c.get("/autodelete").Body.String()
	for _, want := range []string{`href="/autodelete?preview=1#ready">Delete now…</a>`, "Delete now</b> lets you delete watched files by hand"} {
		if !strings.Contains(page, want) {
			t.Errorf("page should contain %q", want)
		}
	}
	if strings.Contains(page, `action="/autodelete/now"`) {
		t.Error("the delete button belongs on the preview, after the list")
	}
	// Nothing ready: the preview has no delete button.
	if p := c.get("/autodelete?preview=1").Body.String(); !strings.Contains(p, "Nothing is ready to delete.") || !strings.Contains(p, "Watched, still waiting") ||
		!strings.Contains(p, "Nothing is waiting.") || strings.Contains(p, `action="/autodelete/now"`) {
		t.Error("with nothing ready there is nothing to delete now")
	}
	// Nothing ticked: nothing happens.
	w := c.form("/autodelete/now", url.Values{})
	if w.Code != 303 || w.Header().Get("Location") != "/autodelete?preview=1" {
		t.Fatalf("no keys: %d %s", w.Code, w.Header().Get("Location"))
	}
	if p := c.get("/autodelete?preview=1").Body.String(); !strings.Contains(p, "Nothing was ticked, so nothing was deleted.") {
		t.Error("should say nothing was ticked")
	}
	// A key that isn't a ready file starts the job, which deletes nothing.
	w = c.form("/autodelete/now", url.Values{"key": {"arr|radarr|12345"}})
	if w.Code != 303 || w.Header().Get("Location") != "/autodelete" {
		t.Fatalf("with a key: %d %s", w.Code, w.Header().Get("Location"))
	}
}

func TestDeletePreviewSitsUnderTheMasterSwitch(t *testing.T) {
	h, _ := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	page := c.get("/autodelete").Body.String()
	order := []string{"Master switch and scope", "What would be deleted now", "Your shows and movies", "Plex DVR recordings"}
	at := -1
	for _, title := range order {
		i := strings.Index(page, "<h2>"+title+"</h2>")
		if i < 0 || i < at {
			t.Fatalf("%q should come after the section before it (found at %d, previous at %d)", title, i, at)
		}
		at = i
	}
}
