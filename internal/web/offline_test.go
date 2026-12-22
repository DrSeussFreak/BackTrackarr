package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Downloads: Frontarr reports what each device has; a person sees their own,
// "See everyone's downloads" sees everyone's but never a hidden library;
// removing waits for the device; stopping someone takes away the permission.
func TestOfflineDownloads(t *testing.T) {
	_, h, st := newPermServer(t)
	ctx := context.Background()
	if _, err := st.DB.ExecContext(ctx, `INSERT INTO plex_items (server_id, rating_key, section_id, section_title, type, guid, title, year, seen_at, added_at) VALUES
		('srv', '1', '1', 'Films', 'movie', 'plex://movie/a', 'Open Film', 2020, 1, 1), ('srv', '2', '2', 'Kids', 'movie', 'plex://movie/z', 'Zanzibar', 2021, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.PlexUser = "KimPlex"
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	if err := st.AddAPIToken(ctx, store.HashSecret("bt_owner"), "admin", "Frontarr"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddAPIToken(ctx, store.HashSecret("bt_kim"), "kim", "Kim's"); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.9.0.8")
	call := func(key, viewer, method, path string, body any) (int, map[string]any) {
		t.Helper()
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		hdr := map[string]string{"Authorization": "Bearer " + key, "Accept": "application/json", "Content-Type": "application/json"}
		if viewer != "" {
			hdr[frontarrViewerHeader] = viewer
		}
		w := c.do(method, path, bytes.NewReader(b), hdr)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	sync := func(person string, owner bool, dev string, full bool, items ...M) map[string]any {
		t.Helper()
		if items == nil {
			items = []M{}
		}
		code, out := call("bt_owner", "", "POST", "/api/offline/sync", M{"person": person, "owner": owner, "full": full,
			"device": M{"id": dev, "name": dev + " name", "app": "android"}, "items": items})
		if code != 200 {
			t.Fatalf("sync %s: %d %v", dev, code, out)
		}
		return out
	}
	film := M{"key": "1", "title": "Open Film", "section": "1", "size": 1000, "status": "done"}
	kids := M{"key": "2", "title": "Zanzibar", "section": "2", "size": 500, "converted": true, "status": "downloading"}
	sync("Boss", true, "boss-mac", true, film)
	sync("KimPlex", false, "kim-phone", true, film, kids)
	sync("stranger", false, "str-phone", true, M{"key": "1", "title": "Open Film", "section": "1", "size": 1000, "status": "failed"})

	titles := func(out map[string]any) []string {
		var ts []string
		for _, it := range out["items"].([]any) {
			m := it.(map[string]any)
			ts = append(ts, m["name"].(string)+":"+m["title"].(string))
		}
		slices.Sort(ts)
		return ts
	}
	// The owner sees everything, by person and device, with totals.
	code, out := call("bt_owner", "owner", "GET", "/api/offline", nil)
	if code != 200 || out["everyone"] != true || len(out["items"].([]any)) != 4 || len(out["people"].([]any)) != 3 || len(out["devices"].([]any)) != 3 {
		t.Fatalf("owner's list: %d %v", code, out)
	}
	if tot := out["total"].(map[string]any); tot["bytes"].(float64) != 3500 || tot["files"].(float64) != 4 {
		t.Fatalf("totals: %v", tot)
	}
	// Kim is shown by her sign-in name, and sees only her own.
	_, out = call("bt_owner", "KimPlex", "GET", "/api/offline", nil)
	if got := titles(out); out["everyone"] != false || !slices.Equal(got, []string{"kim:Open Film", "kim:Zanzibar"}) {
		t.Fatalf("kim's own: %v %v", got, out)
	}
	// Someone nobody is linked to sees their own too.
	_, out = call("bt_owner", "stranger", "GET", "/api/offline", nil)
	if got := titles(out); !slices.Equal(got, []string{"stranger:Open Film"}) {
		t.Fatalf("stranger's own: %v", got)
	}
	// Filters and search.
	_, out = call("bt_owner", "owner", "GET", "/api/offline?q=zanz", nil)
	if got := titles(out); !slices.Equal(got, []string{"kim:Zanzibar"}) {
		t.Fatalf("search: %v", got)
	}
	_, out = call("bt_owner", "owner", "GET", "/api/offline?device=boss-mac", nil)
	if got := titles(out); !slices.Equal(got, []string{"Boss:Open Film"}) {
		t.Fatalf("by device: %v", got)
	}
	_, out = call("bt_owner", "owner", "GET", "/api/offline?status=failed", nil)
	if got := titles(out); !slices.Equal(got, []string{"stranger:Open Film"}) {
		t.Fatalf("by status: %v", got)
	}

	// Seeing everyone's never shows a hidden library.
	addAccount(t, st, "bob", roleMember, "bob-password-1")
	b, _ := st.GetAccount(ctx, "bob")
	b.PlexUser = "BobPlex"
	b.Grants = []string{"downloads.everyone"}
	b.Denies = []string{"plexlib:2"}
	if err := st.UpdateAccount(ctx, *b); err != nil {
		t.Fatal(err)
	}
	_, out = call("bt_owner", "BobPlex", "GET", "/api/offline", nil)
	if got := titles(out); out["everyone"] != true || out["can_stop"] != false || slices.Contains(got, "kim:Zanzibar") || len(got) != 3 {
		t.Fatalf("bob sees a hidden library: %v %v", got, out)
	}
	for _, p := range out["people"].([]any) {
		if m := p.(map[string]any); m["name"] == "kim" && m["bytes"].(float64) != 1000 {
			t.Fatalf("a hidden library counted in the totals: %v", m)
		}
	}

	// Kim can't remove the stranger's; she can remove her own.
	_, out = call("bt_owner", "owner", "GET", "/api/offline?device=str-phone", nil)
	strID := out["items"].([]any)[0].(map[string]any)["id"]
	if code, _ := call("bt_owner", "KimPlex", "POST", "/api/offline/remove", M{"id": strID}); code != http.StatusNotFound {
		t.Fatalf("kim removed someone else's: %d", code)
	}
	if code, out := call("bt_owner", "KimPlex", "POST", "/api/offline/remove", M{"all": true}); code != 200 || out["count"].(float64) != 2 {
		t.Fatalf("kim removes her own: %d %v", code, out)
	}
	_, out = call("bt_owner", "owner", "GET", "/api/offline?status=removing", nil)
	if got := titles(out); len(got) != 2 {
		t.Fatalf("waiting for the device: %v", got)
	}
	// The phone checks in, is told to delete both, deletes one.
	got := sync("KimPlex", false, "kim-phone", true, kids)["remove"].([]any)
	if len(got) != 1 || got[0] != "2" {
		t.Fatalf("remove order after the film went: %v", got)
	}
	got = sync("KimPlex", false, "kim-phone", true)["remove"].([]any)
	if len(got) != 0 {
		t.Fatalf("nothing left to remove: %v", got)
	}
	_, out = call("bt_owner", "owner", "GET", "/api/offline?person=kimplex", nil)
	if len(out["items"].([]any)) != 0 {
		t.Fatalf("removed ones still listed: %v", out["items"])
	}
	_, out = call("bt_owner", "owner", "GET", "/api/offline?person=kimplex&removed=1", nil)
	if len(out["items"].([]any)) != 2 {
		t.Fatalf("removed ones gone from the history: %v", out["items"])
	}
	// Downloading it again starts afresh, with no removal waiting.
	if got := sync("KimPlex", false, "kim-phone", false, film)["remove"].([]any); len(got) != 0 {
		t.Fatalf("a new download was removed at once: %v", got)
	}
	// Remove everything everywhere, then keep one.
	if code, out := call("bt_owner", "owner", "POST", "/api/offline/remove", M{"all": true}); code != 200 || out["count"].(float64) != 3 {
		t.Fatalf("remove all: %d %v", code, out)
	}
	if code, _ := call("bt_owner", "owner", "POST", "/api/offline/keep", M{"device": "boss-mac"}); code != 200 {
		t.Fatal("keep")
	}
	if got := sync("Boss", true, "boss-mac", false)["remove"].([]any); len(got) != 0 {
		t.Fatalf("kept, yet removed: %v", got)
	}

	// Stopping: only with People; a linked person loses the permission.
	if code, _ := call("bt_owner", "BobPlex", "POST", "/api/offline/stop", M{"person": "KimPlex", "stop": true}); code != http.StatusForbidden {
		t.Fatalf("bob stopped kim: %d", code)
	}
	if code, out := call("bt_owner", "owner", "POST", "/api/offline/stop", M{"person": "KimPlex", "stop": true}); code != 200 || out["allowed"] != false {
		t.Fatalf("stop kim: %d %v", code, out)
	}
	if a, _ := st.GetAccount(ctx, "kim"); !slices.Contains(a.Denies, "offline") {
		t.Fatalf("kim's permission: %v", a.Denies)
	}
	if out := sync("KimPlex", false, "kim-phone", false); out["allowed"] != false || out["message"] == nil {
		t.Fatalf("kim may still download: %v", out)
	}
	call("bt_owner", "owner", "POST", "/api/offline/stop", M{"person": "KimPlex", "stop": false})
	if _, out := call("bt_owner", "", "GET", "/api/offline/allowed?person=kimplex", nil); out["allowed"] != true {
		t.Fatalf("kim back on: %v", out)
	}
	// Someone with no sign-in here; and never the owner.
	call("bt_owner", "owner", "POST", "/api/offline/stop", M{"person": "stranger", "stop": true})
	if _, out := call("bt_owner", "", "GET", "/api/offline/allowed?person=Stranger", nil); out["allowed"] != false {
		t.Fatalf("stranger still allowed: %v", out)
	}
	if code, _ := call("bt_owner", "owner", "POST", "/api/offline/stop", M{"person": "boss", "stop": true}); code != http.StatusBadRequest {
		t.Fatalf("stopped the owner: %d", code)
	}
	// Only the owner's key reports; a member's own key can't.
	if code, _ := call("bt_kim", "", "POST", "/api/offline/sync", M{"person": "KimPlex", "device": M{"id": "x"}, "items": []M{}}); code != http.StatusForbidden {
		t.Fatalf("a member's key reported downloads: %d", code)
	}
	// And a member's key can't use the viewer header to see everyone's.
	if _, out := call("bt_kim", "owner", "GET", "/api/offline", nil); out["everyone"] != false {
		t.Fatalf("a member's key claimed the owner: %v", out)
	}
}

// Everyone could download before it was a permission: saved roles get it once.
func TestOfflineAddedToRoles(t *testing.T) {
	s, _, st := newPermServer(t)
	ctx := context.Background()
	if err := st.SaveRole(ctx, store.Role{ID: "family", Name: "Family", Perms: []string{"home"}}); err != nil {
		t.Fatal(err)
	}
	roles, err := s.roles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roles {
		if !slices.Contains(r.Perms, "offline") {
			t.Fatalf("%s can't download: %v", r.ID, r.Perms)
		}
	}
	// Taken away later, it stays away.
	st.SaveRole(ctx, store.Role{ID: "family", Name: "Family", Perms: []string{"home"}})
	roles, _ = s.roles(ctx)
	for _, r := range roles {
		if r.ID == "family" && slices.Contains(r.Perms, "offline") {
			t.Fatal("offline came back")
		}
	}
}

// The Downloads page: admins see everyone's, a member their own, and the
// menu links to it for both.
func TestDownloadsPage(t *testing.T) {
	_, h, st := newPermServer(t)
	ctx := context.Background()
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	if err := st.AddAPIToken(ctx, store.HashSecret("bt_owner"), "admin", "Frontarr"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddAPIToken(ctx, store.HashSecret("bt_kim"), "kim", "Kim's"); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.9.0.9")
	page := func(key string) string {
		t.Helper()
		w := c.do("GET", "/downloads", nil, map[string]string{"Authorization": "Bearer " + key, "Accept": "text/html"})
		if w.Code != 200 {
			t.Fatalf("downloads page with %s: %d", key, w.Code)
		}
		return w.Body.String()
	}
	for key, want := range map[string]string{"bt_owner": "Who has downloaded what", "bt_kim": "My downloads"} {
		b := page(key)
		if !strings.Contains(b, want) || !strings.Contains(b, `href="/downloads"`) || !strings.Contains(b, "downloads.js") {
			t.Errorf("%s: page doesn't show %q, the menu link or its script", key, want)
		}
	}
}
