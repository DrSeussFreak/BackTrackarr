package web

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestDropAndUndropAShow(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	m := model.Media{Kind: model.Episode, Title: "Pilot", ShowTitle: "Best Medicine", Season: 1, Episode: 1}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	st.RecordPlay(ctx, m.ID, "sam", time.Now().Add(-time.Hour), "test", "", false)

	page := c.get("/show?t=Best+Medicine&user=sam").Body.String()
	if !strings.Contains(page, "⊘ Drop show") || strings.Contains(page, "Undrop") {
		t.Fatal("the show page should offer Drop show")
	}
	// A season page offers it too: it drops the whole show.
	if p := c.get("/show?t=Best+Medicine&s=1&user=sam").Body.String(); !strings.Contains(p, "⊘ Drop show") {
		t.Fatal("a season page should offer Drop show")
	}
	// And an episode's page.
	if p := c.get("/title/" + strconv.FormatInt(m.ID, 10) + "?user=sam").Body.String(); !strings.Contains(p, "⊘ Drop show") {
		t.Fatal("an episode page should offer Drop show")
	}
	w := c.form("/show/drop", url.Values{"title": {"Best Medicine"}, "user": {"sam"}, "back": {"/show?t=Best+Medicine&user=sam"}})
	if w.Code != 303 || w.Header().Get("Location") != "/show?t=Best+Medicine&user=sam" {
		t.Fatalf("drop: %d %s", w.Code, w.Header().Get("Location"))
	}
	if !st.IsDropped(ctx, "sam", "best medicine") {
		t.Fatal("not dropped")
	}
	page = c.get("/show?t=Best+Medicine&user=sam").Body.String()
	for _, want := range []string{"Dropped Best Medicine for", "⊘ Dropped · Undrop"} {
		if !strings.Contains(page, want) {
			t.Errorf("after dropping, the show page should contain %q", want)
		}
	}
	if p := c.get("/title/" + strconv.FormatInt(m.ID, 10) + "?user=sam").Body.String(); !strings.Contains(p, "⊘ Show dropped · Undrop") {
		t.Error("a dropped show's episode page should offer Undrop")
	}
	// It's listed on the watchlist page with an Undrop button.
	if p := c.get("/watchlist?user=sam").Body.String(); !strings.Contains(p, "Dropped shows") || !strings.Contains(p, "<b>Best Medicine</b>") {
		t.Error("the watchlist page should list dropped shows")
	}
	// A new play is recorded and it stays dropped.
	m2 := model.Media{Kind: model.Episode, Title: "Two", ShowTitle: "Best Medicine", Season: 1, Episode: 2}
	st.UpsertMedia(ctx, &m2)
	if added, err := st.RecordPlay(ctx, m2.ID, "sam", time.Now(), "test", "", false); err != nil || !added {
		t.Fatalf("a play of a dropped show must still be recorded: %v %v", added, err)
	}
	if !st.IsDropped(ctx, "sam", "Best Medicine") {
		t.Fatal("watching it again must not undrop it")
	}
	// Undrop.
	c.form("/show/drop", url.Values{"title": {"Best Medicine"}, "user": {"sam"}, "undo": {"1"}, "back": {"/watchlist#dropped"}})
	if st.IsDropped(ctx, "sam", "Best Medicine") {
		t.Fatal("undrop didn't")
	}
	if p := c.get("/watchlist?user=sam").Body.String(); strings.Contains(p, "Dropped shows") {
		t.Error("nothing dropped: no Dropped shows section")
	}
}

// The apps drop and undrop through the API, and the show API says which.
func TestDropShowAPI(t *testing.T) {
	ctx := context.Background()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.7")
	m := model.Media{Kind: model.Episode, Title: "Pilot", ShowTitle: "Bad Monkey", Season: 2, Episode: 1}
	if err := st.UpsertMedia(ctx, &m); err != nil {
		t.Fatal(err)
	}
	st.RecordPlay(ctx, m.ID, "sam", time.Now().Add(-time.Hour), "test", "", false)

	if b := c.get("/api/show?t=Bad+Monkey&s=2&user=sam").Body.String(); !strings.Contains(b, `"dropped":false`) {
		t.Fatalf("show API before: %s", b)
	}
	w := c.form("/api/show/drop", url.Values{"title": {"Bad Monkey"}, "user": {"sam"}})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"dropped":true`) {
		t.Fatalf("drop: %d %s", w.Code, w.Body.String())
	}
	if !st.IsDropped(ctx, "sam", "Bad Monkey") {
		t.Fatal("not dropped")
	}
	if b := c.get("/api/show?t=Bad+Monkey&s=2&user=sam").Body.String(); !strings.Contains(b, `"dropped":true`) {
		t.Fatalf("show API after: %s", b)
	}
	w = c.form("/api/show/drop", url.Values{"title": {"Bad Monkey"}, "user": {"sam"}, "undo": {"1"}})
	if w.Code != 200 || st.IsDropped(ctx, "sam", "Bad Monkey") {
		t.Fatalf("undrop: %d %s", w.Code, w.Body.String())
	}
	if w := c.form("/api/show/drop", url.Values{"user": {"sam"}}); w.Code != 400 {
		t.Fatalf("no title: %d", w.Code)
	}
}
