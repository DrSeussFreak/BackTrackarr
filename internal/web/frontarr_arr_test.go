package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestArrAllowed(t *testing.T) {
	for _, c := range []struct {
		kind, method, path, cmd, body string
		ok                            bool
	}{
		{"sonarr", "GET", "series", "", "", true},
		{"sonarr", "GET", "calendar", "", "", true},
		{"sonarr", "GET", "config/host", "", "", false},
		{"sonarr", "POST", "release", "", "{}", true},
		{"sonarr", "POST", "command", "", `{"name":"EpisodeSearch","episodeIds":[1]}`, true},
		{"sonarr", "POST", "command", "", `{"name":"Shutdown"}`, false},
		{"sonarr", "POST", "system/restart", "", "", false},
		{"radarr", "DELETE", "movie/4", "", "", true},
		{"radarr", "DELETE", "system/backup/1", "", "", false},
		{"radarr", "PUT", "movie/4", "", "{}", true},
		{"radarr", "PUT", "config/ui", "", "{}", false},
		{"radarr", "GET", "../config", "", "", false},
		{"bazarr", "PATCH", "episodes/subtitles", "", "", true},
		{"bazarr", "PATCH", "series", "", "", true},
		{"sonarr", "PATCH", "series", "", "", false},
		{"bazarr", "POST", "system/settings", "", "", false},
		{"mylar", "GET", "", "getIndex", "", true},
		{"mylar", "GET", "", "shutdown", "", false},
	} {
		q := map[string][]string{}
		if c.cmd != "" {
			q["cmd"] = []string{c.cmd}
		}
		if got := arrAllowed(c.kind, c.method, c.path, q, []byte(c.body)); got != c.ok {
			t.Errorf("%s %s %s %s: got %v", c.kind, c.method, c.path, c.cmd, got)
		}
	}
}

func TestFrontarrArrProxy(t *testing.T) {
	var seen []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		seen = append(seen, r.Method+" "+r.URL.RequestURI()+" "+r.Header.Get("X-Api-Key")+" "+string(b))
		if r.Header.Get("X-Api-Key") != "secret2" {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"id":1,"title":"A"}]`))
	}))
	defer fake.Close()
	h, _ := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.3")
	json1 := map[string]string{"Content-Type": "application/json"}
	post := func(body string) string {
		return c.do("POST", "/api/arr/shared", strings.NewReader(body), json1).Body.String()
	}
	t.Cleanup(func() { // the settings are kept for the whole test run
		for _, sl := range []string{"RADARR", "RADARR_2", "LIDARR_2"} {
			post(`{"kind":"` + strings.ToLower(sl[:6]) + `","slot":"` + sl + `","remove":true}`)
		}
	})
	post(`{"kind":"radarr","url":"http://10.0.0.5:7878","key":"k1"}`)
	post(`{"kind":"radarr","slot":"RADARR_2","url":"` + fake.URL + `","key":"secret2"}`)
	post(`{"kind":"lidarr","slot":"LIDARR_2","url":"` + fake.URL + `","key":"bad"}`)

	// Keys can be left out of the list.
	var l struct {
		Apps  []sharedArr
		Proxy bool
	}
	json.Unmarshal(c.do("GET", "/api/arr/shared?keys=0", nil, nil).Body.Bytes(), &l)
	if !l.Proxy || len(l.Apps) != 3 || l.Apps[1].Key != "" || l.Apps[2].Slot != "LIDARR_2" {
		t.Fatalf("%+v", l)
	}
	w := c.do("GET", "/api/frontarr/arr/RADARR_2/movie?tmdbId=5", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"title":"A"`) || seen[0] != "GET /api/v3/movie?tmdbId=5 secret2 " {
		t.Fatal(w.Code, w.Body.String(), seen)
	}
	w = c.do("POST", "/api/frontarr/arr/RADARR_2/command", strings.NewReader(`{"name":"MoviesSearch","movieIds":[1]}`), json1)
	if w.Code != 200 || !strings.Contains(seen[1], `"MoviesSearch"`) {
		t.Fatal(w.Code, seen)
	}
	n := len(seen)
	if w = c.do("POST", "/api/frontarr/arr/RADARR_2/command", strings.NewReader(`{"name":"Shutdown"}`), json1); w.Code != 403 || len(seen) != n {
		t.Fatal("a shutdown got through:", w.Code)
	}
	if w = c.do("GET", "/api/frontarr/arr/RADARR_7/movie", nil, nil); w.Code != 404 {
		t.Fatal(w.Code)
	}
	// A refused key says so in Frontarr's error shape, not as a 401.
	if w = c.do("GET", "/api/frontarr/arr/LIDARR_2/artist", nil, nil); w.Code != 502 || !strings.Contains(w.Body.String(), "errorMessage") || seen[len(seen)-1][:19] != "GET /api/v1/artist " {
		t.Fatal(w.Code, w.Body.String(), seen)
	}
	// Rename and remove, keeping the key.
	if b := post(`{"kind":"radarr","slot":"RADARR_2","name":"Radarr 4K"}`); !strings.Contains(b, `"changed":true`) {
		t.Fatal(b)
	}
	if b := post(`{"kind":"radarr","slot":"RADARR_2","url":"http://elsewhere"}`); !strings.Contains(b, "bad request") {
		t.Fatal("a saved key was moved to another address:", b)
	}
	json.Unmarshal(c.do("GET", "/api/arr/shared", nil, nil).Body.Bytes(), &l)
	if l.Apps[1].Name != "radarr 4k" || l.Apps[1].Key != "secret2" {
		t.Fatalf("%+v", l.Apps[1])
	}
	post(`{"kind":"lidarr","slot":"LIDARR_2","remove":true}`)
	json.Unmarshal(c.do("GET", "/api/arr/shared", nil, nil).Body.Bytes(), &l)
	if len(l.Apps) != 2 {
		t.Fatalf("not removed: %+v", l.Apps)
	}
}
