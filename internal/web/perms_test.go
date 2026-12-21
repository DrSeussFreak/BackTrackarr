package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/auth"
	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// newPermServer is a server with the owner "admin" / "s3cret-owner".
func newPermServer(t *testing.T) (*Server, http.Handler, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := &config.Config{AdminUser: "admin", AdminPassword: "s3cret-owner", WebhookToken: "hook", SessionTTL: 24 * time.Hour, WatchedPercent: 80}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	eng := core.New(context.Background(), cfg, st, nil, nil, log)
	t.Cleanup(func() { eng.Jobs.Wait(10 * time.Second) })
	s := New(cfg, st, eng, log)
	return s, s.Handler(), st
}

func addAccount(t *testing.T, st *store.Store, name, role, pw string) {
	t.Helper()
	h, err := auth.HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAccount(context.Background(), store.Account{Name: name, Password: h, Role: role}); err != nil {
		t.Fatal(err)
	}
}

func signIn(t *testing.T, h http.Handler, ip, user, pw string) *client {
	t.Helper()
	c := newClient(t, h, ip)
	if w := c.form("/login", url.Values{"username": {user}, "password": {pw}}); w.Code != http.StatusSeeOther {
		t.Fatalf("sign in as %s: %d %s", user, w.Code, w.Body.String())
	}
	return c
}

var wildcardRe = regexp.MustCompile(`\{[^}]*\}`)

// concrete turns a route pattern into a method and a path that reaches it.
func concrete(pattern string) (string, string) {
	method, path, _ := strings.Cut(pattern, " ")
	path = strings.ReplaceAll(path, "{$}", "")
	path = wildcardRe.ReplaceAllString(path, "1")
	return method, path
}

func TestEveryRouteHasAPermission(t *testing.T) {
	s, _, _ := newPermServer(t)
	registered := map[string]bool{}
	var missing []string
	for _, p := range s.adminMux.patterns {
		registered[p] = true
		need, ok := routePerms[p]
		if !ok {
			missing = append(missing, p)
			continue
		}
		if _, known := permByKey[need]; !known && need != permAnyone {
			t.Errorf("route %q needs unknown permission %q", p, need)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("routes with no permission in routePerms (they are admin-only until listed):\n  %s", strings.Join(missing, "\n  "))
	}
	for p := range routePerms {
		if !registered[p] {
			t.Errorf("routePerms lists %q, which no longer exists", p)
		}
	}
}

// TestNoPermissionGets403 walks every route behind sign-in as someone whose
// role allows nothing: each must answer 403, except the few anyone may use.
func TestNoPermissionGets403(t *testing.T) {
	s, h, st := newPermServer(t)
	if err := st.SaveRole(context.Background(), store.Role{ID: "nothing", Name: "Nothing"}); err != nil {
		t.Fatal(err)
	}
	addAccount(t, st, "nobody", "nothing", "nobody-password")
	c := signIn(t, h, "10.9.0.1", "nobody", "nobody-password")
	checked := 0
	for _, p := range s.adminMux.patterns {
		need := routePerms[p]
		method, path := concrete(p)
		w := c.do(method, path, strings.NewReader(""), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
		if need == permAnyone {
			if w.Code == http.StatusForbidden {
				t.Errorf("%s: anyone signed in may use it, got 403", p)
			}
			continue
		}
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: want 403 for someone with no permissions, got %d", p, w.Code)
		}
		checked++
	}
	if checked < 150 {
		t.Fatalf("only %d routes checked; is the route list being recorded?", checked)
	}
}

// TestMemberKeepsOutOfAdminRoutes: the default Member role can't reach the
// owner's pages, notably Settings, Notifications, Connections, auto-delete,
// the release searches and Upgrades.
func TestMemberKeepsOutOfAdminRoutes(t *testing.T) {
	s, h, st := newPermServer(t)
	addAccount(t, st, "sam", roleMember, "sam-password-1")
	c := signIn(t, h, "10.9.0.2", "sam", "sam-password-1")
	for _, p := range s.adminMux.patterns {
		need, listed := routePerms[p]
		admin := !listed || (need != permAnyone && permByKey[need].Group == groupAdmin)
		if !admin {
			continue
		}
		method, path := concrete(p)
		if w := c.do(method, path, nil, nil); w.Code != http.StatusForbidden {
			t.Errorf("member reached %s: %d", p, w.Code)
		}
	}
	for _, path := range []string{"/settings", "/notifications", "/connections", "/autodelete", "/people", "/health"} {
		w := c.get(path)
		if w.Code != http.StatusForbidden {
			t.Errorf("GET %s: %d", path, w.Code)
		}
		if !strings.Contains(w.Body.String(), "have access") {
			t.Errorf("GET %s: the page should say so plainly", path)
		}
		if !strings.Contains(w.Body.String(), "Ask the admin for access") {
			t.Errorf("GET %s: the page should offer to ask for access", path)
		}
	}
	for _, path := range []string{"/arr/search", "/settings/upgrades", "/settings/upgrades/apply", "/autodelete/run"} {
		if w := c.form(path, url.Values{}); w.Code != http.StatusForbidden {
			t.Errorf("POST %s: %d", path, w.Code)
		}
	}
	// What a member may use works.
	for _, path := range []string{"/", "/history", "/security", "/requests"} {
		if w := c.get(path); w.Code != http.StatusOK {
			t.Errorf("member GET %s: %d", path, w.Code)
		}
	}
	// Admin-only pieces aren't on their pages: the menu has no Settings.
	body := c.get("/history").Body.String()
	if strings.Contains(body, `href="/settings"`) && !strings.Contains(body, "bt-deny") {
		t.Error("a member's page links to Settings without the rules that take it away")
	}
	if strings.Contains(body, `>Upkeep<`) {
		t.Error("a member sees the Upkeep menu")
	}
}

func TestOwnerAlwaysHasEverything(t *testing.T) {
	s, h, _ := newPermServer(t)
	c := signIn(t, h, "10.9.0.3", "admin", "s3cret-owner")
	for _, p := range s.adminMux.patterns {
		method, path := concrete(p)
		if method != "GET" {
			continue
		}
		if w := c.do(method, path, nil, nil); w.Code == http.StatusForbidden {
			t.Errorf("owner refused %s", p)
		}
	}
	// The owner can't be changed or removed from the People page.
	for _, path := range []string{"/people/admin", "/people/admin/delete", "/people/admin/reset"} {
		c.form(path, url.Values{"role": {"member"}, "disabled": {"1"}})
	}
	if w := c.get("/settings"); w.Code != http.StatusOK {
		t.Fatalf("owner locked out of settings: %d", w.Code)
	}
}

var inviteLink = regexp.MustCompile(`/join/([A-Za-z0-9_-]+)`)

// TestInviteJoinAndOwnSignIn: an invite makes a person with their own
// password, MFA and tokens, who sees only what their role allows.
func TestInviteJoinAndOwnSignIn(t *testing.T) {
	_, h, st := newPermServer(t)
	owner := signIn(t, h, "10.9.0.4", "admin", "s3cret-owner")
	w := owner.form("/people/invite", url.Values{"role": {"member"}, "note": {"Sam"}, "plex_user": {"sam"}})
	m := inviteLink.FindStringSubmatch(w.Body.String())
	if m == nil {
		t.Fatalf("no invite link on the page: %d", w.Code)
	}
	guest := newClient(t, h, "10.9.0.5")
	if w := guest.get("/join/" + m[1]); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "invited") {
		t.Fatalf("join page: %d", w.Code)
	}
	if w := guest.form("/join/"+m[1], url.Values{"username": {"admin"}, "password": {"long-enough-pw"}, "password2": {"long-enough-pw"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("taking the owner's name: %d", w.Code)
	}
	if w := guest.form("/join/"+m[1], url.Values{"username": {"Sam"}, "display": {"Sam"}, "password": {"long-enough-pw"}, "password2": {"long-enough-pw"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("join: %d %s", w.Code, w.Body.String())
	}
	a, _ := st.GetAccount(context.Background(), "sam")
	if a == nil || a.Role != roleMember || a.PlexUser != "sam" {
		t.Fatalf("account: %+v", a)
	}
	if w := guest.form("/join/"+m[1], url.Values{"username": {"other"}, "password": {"long-enough-pw"}, "password2": {"long-enough-pw"}}); w.Code != http.StatusNotFound {
		t.Fatalf("an invite works once: %d", w.Code)
	}
	// Signed in already after joining.
	if w := guest.get("/security?welcome=1"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Welcome") {
		t.Fatalf("security after join: %d", w.Code)
	}
	// Their own authenticator app: start, and the secret is theirs alone.
	guest.form("/security/totp/start", url.Values{})
	if tt, _ := st.GetTOTP(context.Background(), "sam"); tt == nil {
		t.Fatal("authenticator not started for the person")
	}
	if tt, _ := st.GetTOTP(context.Background(), "admin"); tt != nil {
		t.Fatal("the person's authenticator went to the owner")
	}
	// Their own API token carries their permissions.
	w = guest.form("/security/tokens", url.Values{"name": {"phone"}})
	tok := regexp.MustCompile(`bt_[A-Za-z0-9_-]+`).FindString(w.Body.String())
	if tok == "" {
		t.Fatal("no token shown")
	}
	app := newClient(t, h, "10.9.0.6")
	bearer := map[string]string{"Authorization": "Bearer " + tok}
	if w := app.do("GET", "/api/me", nil, bearer); w.Code != http.StatusOK {
		t.Fatalf("token /api/me: %d", w.Code)
	}
	if w := app.do("GET", "/api/notices", nil, bearer); w.Code != http.StatusForbidden {
		t.Fatalf("token reached an admin API: %d", w.Code)
	}
	// Signing in with a password works, any case of the name.
	signIn(t, h, "10.9.0.7", "SAM", "long-enough-pw")
	// Switched off: sessions and tokens stop.
	owner.form("/people/sam", url.Values{"disabled": {"1"}})
	if w := app.do("GET", "/api/me", nil, bearer); w.Code != http.StatusUnauthorized {
		t.Fatalf("switched-off token: %d", w.Code)
	}
	if w := guest.do("GET", "/api/me", nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("switched-off session: %d", w.Code)
	}
}

// TestRequestForAccess: a person asks, the admin approves, and the access is
// theirs.
func TestRequestForAccess(t *testing.T) {
	_, h, st := newPermServer(t)
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	kim := signIn(t, h, "10.9.0.8", "kim", "kim-password-1")
	if w := kim.form("/title/1/rate", url.Values{"rating": {"8"}}); w.Code != http.StatusForbidden {
		t.Fatalf("rating before access: %d", w.Code)
	}
	if w := kim.form("/requests", url.Values{"kind": {"access"}, "perm": {"rate"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("request: %d", w.Code)
	}
	if w := kim.form("/requests/1/approve", url.Values{}); w.Code != http.StatusForbidden {
		t.Fatalf("a member approved their own request: %d", w.Code)
	}
	owner := signIn(t, h, "10.9.0.9", "admin", "s3cret-owner")
	if w := owner.get("/requests"); !strings.Contains(w.Body.String(), "Rate titles") {
		t.Fatal("the admin doesn't see the request")
	}
	owner.form("/requests/1/approve", url.Values{"answer": {"ok"}})
	rq, _ := st.GetRequest(context.Background(), 1)
	if rq == nil || rq.Status != "approved" {
		t.Fatalf("request: %+v", rq)
	}
	if w := kim.form("/title/1/rate", url.Values{"rating": {"8"}}); w.Code == http.StatusForbidden {
		t.Fatal("approved access didn't take")
	}
	// The JSON API for the apps.
	w := kim.json("/api/requests", M{"kind": "title", "title": "Some Film (2020)"})
	if w.Code != http.StatusOK {
		t.Fatalf("api request: %d %s", w.Code, w.Body.String())
	}
}

func TestOwnPlaysOnly(t *testing.T) {
	r := httptest.NewRequest("GET", "/history?user=alex&kind=movie", nil)
	r2 := ownPlaysOnly(r, permSet{user: "sam", plexUser: "sam"})
	if r2.URL.Query().Get("user") != "sam" || r2.URL.Query().Get("kind") != "movie" {
		t.Fatalf("query: %s", r2.URL.RawQuery)
	}
	r = httptest.NewRequest("GET", "/?user=", nil)
	if got := ownPlaysOnly(r, permSet{user: "x"}).URL.Query().Get("user"); got != noPlexUser {
		t.Fatalf("someone with no Plex person sees everyone: %q", got)
	}
	r = httptest.NewRequest("POST", "/mark", strings.NewReader("user=alex&id=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if got := ownPlaysOnly(r, permSet{user: "sam", plexUser: "sam"}).FormValue("user"); got != "sam" {
		t.Fatalf("posted user: %q", got)
	}
}

func TestPatternRegexp(t *testing.T) {
	for pat, ok := range map[string][2]string{
		"/lists/{id}/delete": {"/lists/7/delete", "/lists/7/rename"},
		"/{$}":               {"/", "/x"},
		"/settings":          {"/settings", "/settings/x"},
	} {
		re := regexp.MustCompile(patternRegexp(pat))
		if !re.MatchString(ok[0]) || re.MatchString(ok[1]) {
			t.Errorf("%s → %s", pat, re)
		}
	}
}
