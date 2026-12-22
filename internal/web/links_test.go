package web

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Links meant for people use the public address, or the one the browser
// used as the proxy reports it, never the private (LAN) address that apps
// on the network use for webhooks.
func TestLinksForPeopleUseThePublicAddress(t *testing.T) {
	s, h, _ := newPermServer(t)
	s.cfg.PrivateURL = "http://lan.example.internal:8787"

	req := func(host string, hdr map[string]string) *http.Request {
		r := httptest.NewRequest("GET", "/people", nil)
		r.Host = host
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		return r
	}
	for _, c := range []struct {
		base, host string
		hdr        map[string]string
		want       string
	}{
		{"https://tracker.example.com/", "lan.example.internal:8787", nil, "https://tracker.example.com"},
		{"", "lan.example.internal:8787", map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "tracker.example.com"}, "https://tracker.example.com"},
		{"", "lan.example.internal:8787", map[string]string{"X-Forwarded-Proto": "https, http", "X-Forwarded-Host": "tracker.example.com, inner"}, "https://tracker.example.com"},
		{"", "tracker.example.com", map[string]string{"X-Forwarded-Proto": "https"}, "https://tracker.example.com"},
		{"", "tracker.example.com", map[string]string{"X-Forwarded-Host": "evil.example/x"}, "http://tracker.example.com"},
		{"", "tracker.example.com", nil, "http://tracker.example.com"},
	} {
		s.cfg.BaseURL = c.base
		if got := s.baseURL(req(c.host, c.hdr)); got != c.want {
			t.Errorf("base %q host %q %v: got %q, want %q", c.base, c.host, c.hdr, got, c.want)
		}
	}
	if got := s.privateURL(req("tracker.example.com", nil)); got != s.cfg.PrivateURL {
		t.Fatalf("webhooks still use the private address: %q", got)
	}

	// The invite link on People, made from behind the proxy.
	s.cfg.BaseURL = ""
	owner := signIn(t, h, "10.9.0.4", "admin", "s3cret-owner")
	owner.do("POST", "/people/invite", strings.NewReader(url.Values{"role": {"member"}, "note": {"Sam"}}.Encode()), map[string]string{
		"Content-Type": "application/x-www-form-urlencoded", "X-Forwarded-Proto": "https", "X-Forwarded-Host": "tracker.example.com"})
	body := owner.get("/people").Body.String()
	if m := regexp.MustCompile(`[a-z]+://[^"<\s]+/join/`).FindString(body); m != "https://tracker.example.com/join/" {
		t.Fatalf("invite link starts %q", m)
	}
}
