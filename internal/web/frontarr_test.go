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
