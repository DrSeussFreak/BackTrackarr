package web

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestFrontarrPairing(t *testing.T) {
	h, st := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.3")
	secret := strings.Repeat("s", 40)
	w := c.do("POST", "/pair/frontarr", strings.NewReader(`{"name":"Frontarr","url":"http://10.0.0.9:8788","code":"123456","secret":"`+secret+`","key":"fr_back"}`), nil)
	var ask struct{ ID string }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &ask) != nil || ask.ID == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	check := func(sec string) (int, string) {
		w := c.do("GET", "/pair/frontarr/"+ask.ID, nil, map[string]string{"X-Pair-Secret": sec})
		return w.Code, w.Body.String()
	}
	if code, b := check(secret); code != 200 || !strings.Contains(b, "waiting") {
		t.Fatal(code, b)
	}
	if code, _ := check("wrong"); code != 404 {
		t.Fatal("a wrong secret was answered:", code)
	}
	if b := c.do("GET", "/frontarr/pair", nil, nil).Body.String(); !strings.Contains(b, "123456") || !strings.Contains(b, "10.0.0.9") {
		t.Fatal("the request isn't shown:", b)
	}
	if w := c.do("POST", "/frontarr/pair/"+ask.ID+"/allow", nil, nil); w.Code >= 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	code, b := check(secret)
	var got struct{ State, Token string }
	json.Unmarshal([]byte(b), &got)
	if code != 200 || got.State != "allowed" || !strings.HasPrefix(got.Token, "bt_") {
		t.Fatal(code, b)
	}
	if code, _ := check(secret); code != 404 {
		t.Error("the key was handed over twice")
	}
	if w := c.do("GET", "/api/me", nil, map[string]string{"Authorization": "Bearer " + got.Token}); w.Code != 200 {
		t.Error("the new key doesn't work:", w.Code)
	}
	if v, _ := st.Settings(context.Background()); v["FRONTARR_API_KEY"] != "fr_back" {
		t.Error("Frontarr's key wasn't kept")
	}
	if v, _ := st.Settings(context.Background()); v["FRONTARR_URL"] != "http://10.0.0.9:8788" {
		t.Error("Frontarr's address wasn't kept:", v["FRONTARR_URL"])
	}
}

func TestSharedArrs(t *testing.T) {
	h, _ := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.3")
	list := func() []sharedArr {
		var out struct{ Apps []sharedArr }
		json.Unmarshal(c.do("GET", "/api/arr/shared", nil, nil).Body.Bytes(), &out)
		return out.Apps
	}
	post := func(body string) string {
		return c.do("POST", "/api/arr/shared", strings.NewReader(body), map[string]string{"Content-Type": "application/json"}).Body.String()
	}
	if b := post(`{"kind":"radarr","url":"http://10.0.0.5:7878/","key":"k1"}`); !strings.Contains(b, `"changed":true`) {
		t.Fatal(b)
	}
	if b := post(`{"kind":"radarr","url":"http://10.0.0.6:7878","key":"k2"}`); !strings.Contains(b, `"changed":false`) {
		t.Fatal("a second Radarr replaced the one here without being asked:", b)
	}
	post(`{"kind":"lidarr","url":"http://10.0.0.5:8686","key":"k3"}`)
	got := list()
	if len(got) != 2 || got[0].Kind != "radarr" || got[0].URL != "http://10.0.0.5:7878" || got[0].Key != "k1" || got[1].Kind != "lidarr" {
		t.Fatalf("%+v", got)
	}
	post(`{"kind":"radarr","url":"http://10.0.0.6:7878","key":"k2","replace":true}`)
	if got := list(); got[0].URL != "http://10.0.0.6:7878" || got[0].Key != "k2" {
		t.Fatalf("not replaced: %+v", got)
	}
	if b := post(`{"kind":"tautulli","url":"http://x","key":"k"}`); !strings.Contains(b, "bad request") {
		t.Fatal(b)
	}
	// Every copy is listed with where it's kept, and a copy can be written by
	// that place without touching the first.
	if b := post(`{"kind":"radarr","slot":"RADARR_2","url":"http://10.0.0.7:7878","key":"k4"}`); !strings.Contains(b, `"changed":true`) {
		t.Fatal(b)
	}
	post(`{"kind":"mylar","url":"http://10.0.0.5:8090","key":"k5"}`)
	got = list()
	slots := []string{}
	for _, a := range got {
		slots = append(slots, a.Slot+"="+a.Name)
	}
	if strings.Join(slots, ",") != "RADARR=radarr,RADARR_2=radarr-2,LIDARR=lidarr,MYLAR=mylar" || got[0].URL != "http://10.0.0.6:7878" {
		t.Fatalf("%v %+v", slots, got)
	}
	for _, bad := range []string{`"slot":"SONARR_2"`, `"slot":"RADARR_10"`, `"slot":"RADARR_1"`, `"slot":"LIDARR_10"`} {
		k := "radarr"
		if strings.Contains(bad, "LIDARR") {
			k = "lidarr"
		}
		if b := post(`{"kind":"` + k + `",` + bad + `,"url":"http://x","key":"k"}`); !strings.Contains(b, "bad request") {
			t.Fatal(bad, b)
		}
	}
}

func TestFrontarrChanged(t *testing.T) {
	h, _ := newTestServer(t, "")
	c := newClient(t, h, "10.0.0.3")
	post := func(body string) (int, string) {
		w := c.do("POST", "/api/frontarr/changed", strings.NewReader(body), map[string]string{"Content-Type": "application/json"})
		return w.Code, w.Body.String()
	}
	if code, b := post(`{"what":"watched"}`); code != 200 || !strings.Contains(b, "ok") {
		t.Fatal(code, b)
	}
	if code, _ := post(`{"what":"rating"}`); code != 400 {
		t.Fatal("a rating needs a title and a person:", code)
	}
	if code, _ := post(`{"what":"delete everything"}`); code != 400 {
		t.Fatal(code)
	}
}
