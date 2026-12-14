package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

func resetPairing() {
	pairing.Lock()
	pairing.url, pairing.away, pairing.key, pairing.using = "", "", "", ""
	pairing.Unlock()
}

// Home first, away when home doesn't answer, and no complaint if one works.
func TestFrontarrAwayAddress(t *testing.T) {
	resetPairing()
	t.Cleanup(resetPairing)
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fr_back" {
			http.Error(w, "no", 401)
			return
		}
		switch r.URL.Path {
		case "/api/me":
			io.WriteString(w, `{"signedIn":true,"name":"Owner","server":"Test"}`)
		case "/api/activity":
			io.WriteString(w, `{"streams":[]}`)
		}
	}))
	defer away.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()

	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.3")
	body := `{"name":"Frontarr","url":"` + deadURL + `","away":"` + away.URL + `","code":"123456","secret":"` + strings.Repeat("s", 40) + `","key":"fr_back"}`
	w := c.do("POST", "/pair/frontarr", strings.NewReader(body), nil)
	id := strings.Split(strings.Split(w.Body.String(), `"id":"`)[1], `"`)[0]
	c.do("POST", "/frontarr/pair/"+id+"/allow", nil, nil)
	if v, _ := st.Settings(context.Background()); v["FRONTARR_AWAY_URL"] != away.URL || v["FRONTARR_URL"] != deadURL {
		t.Fatalf("addresses not kept: %q %q", v["FRONTARR_URL"], v["FRONTARR_AWAY_URL"])
	}
	b := c.get("/frontarr/pair").Body.String()
	if !strings.Contains(b, "Connected to Plex server") || strings.Contains(b, "isn't answering") {
		t.Fatal("away wasn't used quietly:", b)
	}
	if !strings.Contains(b, away.URL+`</a> <span class="muted">(in use)`) {
		t.Error("the page doesn't say away is in use")
	}

	// Play links: home on the home network, away from outside.
	srv := &Server{cfg: &config.Config{}}
	in := httptest.NewRequest("GET", "/frontarr/play", nil)
	in.RemoteAddr = "10.0.0.3:5000"
	if got := srv.frontarrAddrFor(in); got != deadURL {
		t.Error("at home:", got)
	}
	in.RemoteAddr = "203.0.113.9:5000"
	if got := srv.frontarrAddrFor(in); got != away.URL {
		t.Error("away from home:", got)
	}

	// Typed by hand.
	c.form("/frontarr/addresses", url.Values{"home": {"frontarr.lan:8788"}, "away": {""}})
	if v, _ := st.Settings(context.Background()); v["FRONTARR_URL"] != "http://frontarr.lan:8788" || v["FRONTARR_AWAY_URL"] != "" {
		t.Fatalf("not saved: %q %q", v["FRONTARR_URL"], v["FRONTARR_AWAY_URL"])
	}
	c.form("/frontarr/addresses", url.Values{"home": {"ftp://x"}})
	if v, _ := st.Settings(context.Background()); v["FRONTARR_URL"] != "http://frontarr.lan:8788" {
		t.Error("a bad address was saved")
	}
}

func TestOwnAway(t *testing.T) {
	for base, want := range map[string]string{"https://bt.example.com/": "https://bt.example.com", "http://192.168.1.5:8787": "", "http://nas:8787": "", "": ""} {
		if got := (&Server{cfg: &config.Config{BaseURL: base}}).ownAway(); got != want {
			t.Errorf("%q: %q", base, got)
		}
	}
}

func TestFrontarrGivesAddresses(t *testing.T) {
	resetPairing()
	t.Cleanup(resetPairing)
	fr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/me" && r.Header.Get("Authorization") == "Bearer fr_back" {
			io.WriteString(w, `{"signedIn":true}`)
			return
		}
		http.Error(w, "no", 401)
	}))
	defer fr.Close()
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", 401) }))
	defer other.Close()
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.3")
	st.SaveSettings(context.Background(), map[string]string{"FRONTARR_URL": "http://old.lan:8788", "FRONTARR_API_KEY": "fr_back"}, nil)
	pairing.Lock()
	pairing.url, pairing.key = "http://old.lan:8788", "fr_back"
	pairing.Unlock()
	send := func(b string) string {
		return c.do("POST", "/api/frontarr/addresses", strings.NewReader(b), map[string]string{"Content-Type": "application/json"}).Body.String()
	}
	send(`{"home":"` + other.URL + `","away":"https://fr.example.com"}`)
	v, _ := st.Settings(context.Background())
	if v["FRONTARR_URL"] != "http://old.lan:8788" || v["FRONTARR_AWAY_URL"] != "https://fr.example.com" {
		t.Fatalf("a home address that isn't this Frontarr was taken, or away wasn't: %q %q", v["FRONTARR_URL"], v["FRONTARR_AWAY_URL"])
	}
	send(`{"home":"` + fr.URL + `","away":""}`)
	if v, _ := st.Settings(context.Background()); v["FRONTARR_URL"] != fr.URL || v["FRONTARR_AWAY_URL"] != "https://fr.example.com" {
		t.Fatalf("the new home address wasn't taken: %q %q", v["FRONTARR_URL"], v["FRONTARR_AWAY_URL"])
	}
}

// Frontarr moved: the old address answers wrong, so it's found again on the
// network and the new address is kept.
func TestFrontarrRefind(t *testing.T) {
	resetPairing()
	t.Cleanup(resetPairing)
	scanLAN = false
	t.Cleanup(func() { scanLAN = true })
	fr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/hello":
			io.WriteString(w, `{"app":"frontarr"}`)
		case r.URL.Path == "/api/me" && r.Header.Get("Authorization") == "Bearer fr_back":
			io.WriteString(w, `{"signedIn":true,"name":"Owner","server":"Test"}`)
		case r.URL.Path == "/api/activity":
			io.WriteString(w, `{"streams":[]}`)
		default:
			http.Error(w, "no", 401)
		}
	}))
	defer fr.Close()
	// Something else now answers at the old address.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/hello" {
			io.WriteString(w, `{"app":"frontarr"}`)
			return
		}
		http.Error(w, "no", 401)
	}))
	defer other.Close()
	h, st := newTestServer(t, "")
	// The away address is only there so the search tries the new port.
	st.SaveSettings(context.Background(), map[string]string{"FRONTARR_URL": other.URL, "FRONTARR_AWAY_URL": fr.URL, "FRONTARR_API_KEY": "fr_back"}, nil)
	config.SetOverrides(map[string]string{"FRONTARR_URL": other.URL, "FRONTARR_AWAY_URL": fr.URL, "FRONTARR_API_KEY": "fr_back"})
	t.Cleanup(func() { config.SetOverrides(nil) })
	pairing.Lock()
	pairing.key = "fr_back"
	pairing.Unlock()
	c := newClient(t, h, "10.0.0.3")
	b := c.get("/frontarr/pair?refind=1").Body.String()
	if !strings.Contains(b, "Frontarr moved from "+other.URL+" to "+fr.URL) {
		t.Fatal("not found again:", b)
	}
	if v, _ := st.Settings(context.Background()); v["FRONTARR_URL"] != fr.URL {
		t.Fatal("the new address wasn't kept:", v["FRONTARR_URL"])
	}
	b = c.get("/frontarr/pair?refind=1").Body.String()
	if !strings.Contains(b, "is right") {
		t.Error("a right address was searched again:", b)
	}
}
