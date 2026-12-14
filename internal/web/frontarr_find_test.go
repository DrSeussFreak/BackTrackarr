package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestFrontarrInvitePairs(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hello" && r.URL.RawQuery == "" {
			io.WriteString(w, `{"app":"frontarr"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer fake.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer other.Close()
	if !frontarrLooks(context.Background(), fake.URL, 0x7fffffff) || frontarrLooks(context.Background(), other.URL, 0x7fffffff) {
		t.Fatal("Frontarr isn't told apart")
	}

	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.3")
	if w := c.form("/frontarr/invite", url.Values{"url": {other.URL}}); strings.HasPrefix(w.Header().Get("Location"), other.URL) {
		t.Fatal("an address that isn't Frontarr was opened")
	}
	w := c.form("/frontarr/invite", url.Values{"url": {fake.URL}})
	loc := w.Header().Get("Location")
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(loc, fake.URL+"/#/arr/pairbt/") {
		t.Fatal(w.Code, loc)
	}
	parts := strings.Split(strings.TrimPrefix(loc, fake.URL+"/#/arr/pairbt/"), "/")
	if self, _ := url.PathUnescape(parts[0]); len(parts) != 2 || !strings.HasPrefix(self, "http://") {
		t.Fatal("no address or invite in", loc)
	}
	ask := func(invite string) (string, string) {
		body := `{"name":"Frontarr","url":"http://10.0.0.9:8788","code":"123456","secret":"` + strings.Repeat("s", 40) + `","key":"fr_back","invite":"` + invite + `"}`
		var a struct{ ID string }
		json.Unmarshal(c.do("POST", "/pair/frontarr", strings.NewReader(body), nil).Body.Bytes(), &a)
		b := c.do("GET", "/pair/frontarr/"+a.ID, nil, map[string]string{"X-Pair-Secret": strings.Repeat("s", 40)}).Body.String()
		return a.ID, b
	}
	if _, b := ask("made-up"); !strings.Contains(b, "waiting") {
		t.Fatal("a made-up invite was allowed:", b)
	}
	if _, b := ask(parts[1]); !strings.Contains(b, `"allowed"`) || !strings.Contains(b, "bt_") {
		t.Fatal("the invite didn't pair:", b)
	}
	if _, b := ask(parts[1]); !strings.Contains(b, "waiting") {
		t.Fatal("an invite worked twice:", b)
	}
	if v, _ := st.Settings(context.Background()); v["FRONTARR_URL"] != "http://10.0.0.9:8788" || v["FRONTARR_API_KEY"] != "fr_back" {
		t.Error("Frontarr's address and key weren't kept:", v["FRONTARR_URL"])
	}
	if b := c.get("/frontarr/pair").Body.String(); !strings.Contains(b, "Look on the network") {
		t.Error("no way to look for Frontarr on the page")
	}
}
