package web

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The Mac app runs no scripts, so its Downloads page comes with the list in
// it: a person's own only, with Remove and Keep that work on nothing else.
func TestDownloadsForTheMacApp(t *testing.T) {
	_, h, st := newPermServer(t)
	ctx := context.Background()
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.PlexUser = "KimPlex"
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	if err := st.AddAPIToken(ctx, store.HashSecret("bt_kim"), "kim", "Kim's"); err != nil {
		t.Fatal(err)
	}
	for who, title := range map[string]string{"KimPlex": "Open “Film”", "other": "Not Kim's"} {
		if _, err := st.SyncOffline(ctx, store.OfflineDevice{ID: who + "-phone", Plex: who, Name: who + " phone", App: "android"},
			[]store.OfflineFile{{Key: "1", Title: title, Size: 5 << 20, Status: store.OfflineDone}}, true); err != nil {
			t.Fatal(err)
		}
	}
	c := newClient(t, h, "10.9.0.9")
	page := func() string {
		t.Helper()
		w := c.do("GET", "/downloads", nil, map[string]string{"Authorization": "Bearer bt_kim", "Accept": "application/json", "X-View": "blocks"})
		if w.Code != 200 {
			t.Fatalf("page: %d %s", w.Code, w.Body)
		}
		return w.Body.String()
	}
	post := func(what string, id int64) string {
		t.Helper()
		w := c.do("POST", "/downloads/"+what, strings.NewReader(fmt.Sprintf("id=%d", id)), map[string]string{"Authorization": "Bearer bt_kim",
			"Accept": "application/json", "Content-Type": "application/x-www-form-urlencoded"})
		return w.Body.String()
	}
	files, err := st.OfflineFiles(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, f := range files {
		ids[f.Plex] = f.ID
	}
	p := page()
	for _, want := range []string{"Open “Film”", "5.0 MB", "Downloaded", `"/downloads/remove"`, "Remove “Open “Film”” from KimPlex phone?"} {
		if !strings.Contains(p, want) {
			t.Errorf("no %q in %s", want, p)
		}
	}
	if strings.Contains(p, "Not Kim") || strings.Contains(p, "Loading") {
		t.Errorf("shows someone else's, or waits for a script: %s", p)
	}
	if got := post("remove", ids["other"]); !strings.Contains(got, "any more") {
		t.Errorf("removed someone else's: %s", got)
	}
	if got := post("remove", ids["KimPlex"]); !strings.Contains(got, "next time") {
		t.Errorf("remove: %s", got)
	}
	if p := page(); !strings.Contains(p, "Waiting for the device") || !strings.Contains(p, `"/downloads/keep"`) {
		t.Errorf("not waiting: %s", p)
	}
	if got := post("keep", ids["KimPlex"]); !strings.Contains(got, "Kept") {
		t.Errorf("keep: %s", got)
	}
	files, _ = st.OfflineFiles(ctx, false)
	for _, f := range files {
		if f.RemoveAt != 0 {
			t.Errorf("%s is still to be removed", f.Title)
		}
	}
}
