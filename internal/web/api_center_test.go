package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/auth"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Frontarr asks with the owner's key, for one Plex person at a time. That
// person's own permissions decide; a Plex person nobody is linked to gets
// nothing; and nobody else's key can claim to be someone.
func TestFrontarrActsAsPerson(t *testing.T) {
	s, h, st := newPermServer(t)
	ctx := context.Background()
	pw, _ := auth.HashPassword("kim-password-1")
	if err := st.CreateAccount(ctx, store.Account{Name: "kim", Password: pw, Role: roleMember, PlexUser: "KimPlex"}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddAPIToken(ctx, store.HashSecret("bt_owner"), "admin", "Frontarr"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddAPIToken(ctx, store.HashSecret("bt_kim"), "kim", "Kim's"); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, h, "10.9.0.7")
	call := func(key, person, method, path string, body any) (int, map[string]any) {
		t.Helper()
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		hdr := map[string]string{"Authorization": "Bearer " + key, "Accept": "application/json", "Content-Type": "application/json"}
		if person != "" {
			hdr[frontarrPersonHeader] = person
		}
		w := c.do(method, path, bytes.NewReader(b), hdr)
		out := map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	if code, me := call("bt_owner", "kimplex", "GET", "/api/me", nil); code != 200 || me["user"] != "kim" || me["admin"] != false {
		t.Fatalf("as kim: %d %v", code, me)
	}
	if code, me := call("bt_owner", "owner", "GET", "/api/me", nil); code != 200 || me["admin"] != true {
		t.Fatalf("as the owner: %d %v", code, me)
	}
	if code, _ := call("bt_owner", "stranger", "GET", "/api/me", nil); code != http.StatusForbidden {
		t.Fatalf("an unlinked Plex person got %d", code)
	}
	if code, _ := call("bt_owner", "stranger", "GET", "/api/requests", nil); code != http.StatusForbidden {
		t.Fatalf("an unlinked Plex person saw requests: %d", code)
	}
	if code, me := call("bt_kim", "owner", "GET", "/api/me", nil); code != 200 || me["user"] != "kim" || me["admin"] != false {
		t.Fatalf("someone else's key claimed to be the owner: %d %v", code, me)
	}
	// Members don't see notices.
	if code, _ := call("bt_owner", "KimPlex", "GET", "/api/notices/center", nil); code != http.StatusForbidden {
		t.Fatalf("a member saw the notification center: %d", code)
	}

	// Kim asks; only Kim's own requests come back; Kim can't approve.
	code, out := call("bt_owner", "KimPlex", "POST", "/api/requests", M{"kind": "title", "title": "Heat (1995)"})
	if code != 200 {
		t.Fatalf("ask: %d %v", code, out)
	}
	id := strconv.Itoa(int(out["id"].(float64)))
	call("bt_owner", "owner", "POST", "/api/requests", M{"kind": "other", "title": "the owner's own"})
	code, out = call("bt_owner", "KimPlex", "GET", "/api/requests?all=1", nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) != 1 || out["manage"] != false {
		t.Fatalf("kim's list: %d %v", code, out)
	}
	if row := items[0].(map[string]any); row["mine"] != true || row["kind_label"] != "A movie or show to add" {
		t.Fatalf("row: %v", row)
	}
	if code, _ := call("bt_owner", "KimPlex", "POST", "/api/requests/"+id+"/approve", nil); code != http.StatusForbidden {
		t.Fatalf("kim approved: %d", code)
	}
	code, out = call("bt_owner", "owner", "GET", "/api/requests?all=1", nil)
	if items, _ := out["items"].([]any); code != 200 || len(items) != 2 || out["manage"] != true {
		t.Fatalf("owner's list: %d %v", code, out)
	}
	if code, out := call("bt_owner", "owner", "POST", "/api/requests/"+id+"/approve", M{"answer": "on its way"}); code != 200 || out["message"] != "Approved." {
		t.Fatalf("approve: %d %v", code, out)
	}
	if rq, _ := st.GetRequest(ctx, int64(atoi(id))); rq == nil || rq.Status != "approved" || rq.Answer != "on its way" {
		t.Fatalf("request: %+v", rq)
	}
	if code, _ := call("bt_owner", "owner", "POST", "/api/requests/"+id+"/deny", nil); code != http.StatusConflict {
		t.Fatalf("answering twice: %d", code)
	}
	// Taking back: only your own, only while waiting.
	_, out = call("bt_owner", "KimPlex", "POST", "/api/requests", M{"kind": "other", "title": "a second"})
	id2 := strconv.Itoa(int(out["id"].(float64)))
	if code, _ := call("bt_owner", "KimPlex", "POST", "/api/requests/"+id2+"/cancel", nil); code != 200 {
		t.Fatalf("cancel: %d", code)
	}
	if rq, _ := st.GetRequest(ctx, int64(atoi(id2))); rq != nil {
		t.Fatalf("still there: %+v", rq)
	}

	// The owner's notification center: the requests made notices.
	var list map[string]any
	for i := 0; i < 50; i++ {
		_, list = call("bt_owner", "owner", "GET", "/api/notices/center", nil)
		if items, _ := list["items"].([]any); len(items) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	items, _ = list["items"].([]any)
	if len(items) == 0 {
		t.Fatalf("no notices: %v", list)
	}
	n := items[0].(map[string]any)
	nid := strconv.Itoa(int(n["id"].(float64)))
	if code, one := call("bt_owner", "owner", "GET", "/api/notices/"+nid, nil); code != 200 || one["title"] != n["title"] {
		t.Fatalf("one notice: %d %v", code, one)
	}
	if code, out := call("bt_owner", "owner", "POST", "/api/notices/"+nid, M{"do": "dismiss"}); code != 200 || out["message"] != "Dismissed." {
		t.Fatalf("dismiss: %d %v", code, out)
	}
	if _, one := call("bt_owner", "owner", "GET", "/api/notices/"+nid, nil); one["dismissed"] != true {
		t.Fatalf("not dismissed: %v", one)
	}
	call("bt_owner", "owner", "POST", "/api/notices/"+nid, M{"do": "undo"})
	if _, one := call("bt_owner", "owner", "GET", "/api/notices/"+nid, nil); one["dismissed"] != false {
		t.Fatalf("not back: %v", one)
	}
	if n["kind"] != nil {
		if code, out := call("bt_owner", "owner", "POST", "/api/notices/"+nid, M{"do": "pause:1h"}); code != 200 {
			t.Fatalf("pause: %d %v", code, out)
		} else if k := out["notice"].(map[string]any)["kind"].(map[string]any); k["state"] != "paused" {
			t.Fatalf("kind after pause: %v", k)
		}
		if code, _ := call("bt_owner", "owner", "POST", "/api/notices/"+nid, M{"do": "pause:2y"}); code != http.StatusBadRequest {
			t.Fatalf("a made-up pause: %d", code)
		}
		call("bt_owner", "owner", "POST", "/api/notices/"+nid, M{"do": "on"})
	} else {
		t.Log("request notices have no kind here; pausing not checked")
	}
	if _, list = call("bt_owner", "owner", "GET", "/api/notices/center?seen=1", nil); list["unread"].(float64) != 0 {
		t.Fatalf("seen=1 should clear the count: %v", list["unread"])
	}
	_ = s
}

func atoi(v string) int { n, _ := strconv.Atoi(v); return n }
