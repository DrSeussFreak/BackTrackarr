package web

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/auth"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Frontarr reaches Audiobookshelf through BackTrackarr: the token stays here,
// only allowed paths pass, audio is passed with its range, and only the
// owner's listening place is written.
func TestAudiobookshelfPassThrough(t *testing.T) {
	var got []string
	abs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer abs-secret-token" {
			http.Error(w, "no", 401)
			return
		}
		if r.Header.Get(frontarrPersonHeader) != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("passed on a header it shouldn't: %v", r.Header)
		}
		got = append(got, r.Method+" "+r.URL.RequestURI())
		switch {
		case r.URL.Path == "/api/libraries":
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			io.WriteString(w, `{"libraries":[{"id":"lib1","name":"Books","mediaType":"book"}],"user":{"token":"abs-secret-token","accessToken":"x"},"note":"abs-secret-token"}`)
		case strings.HasSuffix(r.URL.Path, "/file/ino1"):
			w.Header().Set("Content-Type", "audio/mp4")
			w.Header().Set("Set-Cookie", "abs=1")
			if r.Header.Get("Range") != "bytes=2-3" {
				t.Errorf("range not passed: %q", r.Header.Get("Range"))
			}
			w.WriteHeader(http.StatusPartialContent)
			io.WriteString(w, "cd")
		default:
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer abs.Close()

	s, h, st := newPermServer(t)
	ctx := context.Background()
	pw, _ := auth.HashPassword("kim-password-1")
	if err := st.CreateAccount(ctx, store.Account{Name: "kim", Password: pw, Role: roleMember, PlexUser: "KimPlex"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddAPIToken(ctx, store.HashSecret("bt_owner"), "admin", "Frontarr"); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.9.0.7")
	call := func(person, method, path, body string, extra map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		hdr := map[string]string{"Authorization": "Bearer bt_owner", "Accept": "application/json", "Content-Type": "application/json", frontarrPersonHeader: person}
		for k, v := range extra {
			hdr[k] = v
		}
		return c.do(method, path, bytes.NewReader([]byte(body)), hdr)
	}

	if w := call("owner", "GET", "/api/audiobookshelf/libraries", "", nil); w.Code != http.StatusNotFound {
		t.Fatalf("not connected yet: %d", w.Code)
	}
	s.cfg.Shelf.AudiobookshelfURL, s.cfg.Shelf.AudiobookshelfToken = abs.URL, "abs-secret-token"

	w := call("owner", "GET", "/api/audiobookshelf/libraries?token=sneaky", "", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"lib1"`) {
		t.Fatalf("libraries: %d %s", w.Code, w.Body)
	}
	if b := w.Body.String(); strings.Contains(b, "abs-secret-token") || strings.Contains(b, "accessToken") {
		t.Fatalf("the token got out: %s", b)
	}
	if got[0] != "GET /api/libraries" {
		t.Fatalf("asked %q", got[0])
	}

	w = call("KimPlex", "GET", "/api/audiobookshelf/items/li_1/file/ino1", "", map[string]string{"Range": "bytes=2-3"})
	if w.Code != http.StatusPartialContent || w.Body.String() != "cd" || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("audio for a member: %d %q %v", w.Code, w.Body, w.Header())
	}

	for _, bad := range []string{"/api/audiobookshelf/me/listening-sessions", "/api/audiobookshelf/users", "/api/audiobookshelf/items/li_1/../../users", "/api/audiobookshelf/libraries/lib1/scan"} {
		if w := call("owner", "GET", bad, "", nil); w.Code == 200 {
			t.Errorf("%s passed: %d", bad, w.Code)
		}
	}
	for _, bad := range [][2]string{{"POST", "/api/audiobookshelf/me/item/li_1/bookmark"}, {"PATCH", "/api/audiobookshelf/items/li_1/media"}, {"POST", "/api/audiobookshelf/libraries/lib1/scan"}} {
		if w := call("owner", bad[0], bad[1], "{}", nil); w.Code == 200 {
			t.Errorf("write %v passed: %d", bad, w.Code)
		}
	}

	// The owner's place is written; a member's never is.
	if w := call("KimPlex", "PATCH", "/api/audiobookshelf/me/progress/li_1", `{"currentTime":10}`, nil); w.Code != http.StatusForbidden {
		t.Fatalf("a member wrote a place: %d", w.Code)
	}
	if w := call("owner", "PATCH", "/api/audiobookshelf/me/progress/li_1", `{"currentTime":10}`, nil); w.Code != 200 {
		t.Fatalf("owner's place: %d %s", w.Code, w.Body)
	}
	if w := call("owner", "POST", "/api/audiobookshelf/session/ps_9/sync", `{"currentTime":12}`, nil); w.Code != 200 {
		t.Fatalf("sync: %d", w.Code)
	}
	if last := got[len(got)-1]; last != "POST /api/session/ps_9/sync" {
		t.Fatalf("asked %q", last)
	}
	if w := call("stranger", "GET", "/api/audiobookshelf/libraries", "", nil); w.Code != http.StatusForbidden {
		t.Fatalf("an unlinked Plex person read Audiobookshelf: %d", w.Code)
	}
	w = call("owner", "GET", "/api/audiobookshelf", "", nil)
	if !strings.Contains(w.Body.String(), `"saves_place":true`) || !strings.Contains(w.Body.String(), `"connected":true`) {
		t.Fatalf("status: %s", w.Body)
	}
}
