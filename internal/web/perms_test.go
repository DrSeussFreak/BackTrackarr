package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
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
	if w := owner.form("/people/invite", url.Values{"role": {"member"}, "note": {"Sam"}, "plex_user": {"sam"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("making an invite should move on to the People page: %d", w.Code)
	}
	w := owner.get("/people")
	m := inviteLink.FindStringSubmatch(w.Body.String())
	if again := owner.get("/people"); inviteLink.MatchString(again.Body.String()) {
		t.Fatal("the new link should show once")
	}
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

// TestSectionPermissions: a section someone may not use is gone for them
// everywhere (menu, Appearance, /api/sections, /api/me) and its pages are
// refused; allowing it brings it back.
func TestSectionPermissions(t *testing.T) {
	_, h, st := newPermServer(t)
	ctx := context.Background()
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.Denies = []string{"books"}
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	kim := signIn(t, h, "10.9.1.1", "kim", "kim-password-1")
	for _, path := range []string{"/books", "/recs"} { // Books denied; For you isn't in Member
		if w := kim.get(path); w.Code != http.StatusForbidden {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
	if w := kim.get("/games"); w.Code != http.StatusOK {
		t.Errorf("GET /games: %d", w.Code)
	}
	body := kim.get("/history").Body.String()
	for _, link := range []string{`href="/books"`, `href="/recs"`} {
		if strings.Contains(body, link) {
			t.Errorf("menu still links %s", link)
		}
	}
	if !strings.Contains(body, `href="/games"`) {
		t.Error("menu lost Games, which is allowed")
	}
	if strings.Contains(kim.get("/appearance").Body.String(), `name="show" value="books"`) {
		t.Error("Appearance offers to show a section they may not use")
	}
	for _, api := range []string{"/api/sections", "/api/me"} {
		var got struct {
			Hidden []string `json:"hidden"`
		}
		w := kim.do("GET", api, nil, nil)
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: %v", api, err)
		}
		if !slices.Contains(got.Hidden, "books") || !slices.Contains(got.Hidden, "recs") || slices.Contains(got.Hidden, "games") {
			t.Errorf("%s hidden = %v", api, got.Hidden)
		}
	}
	// Saving their sections doesn't store the denied one as their own choice.
	kim.form("/sections", url.Values{"sections_form": {"1"}, "show": {"watchlist", "calendar", "library", "games", "comics"}})
	// Allowed again: it comes back.
	a.Denies = nil
	a.Grants = []string{"recs"}
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	owner := signIn(t, h, "10.9.1.2", "admin", "s3cret-owner")
	owner.form("/people/kim", url.Values{"display": {"Kim"}}) // any save clears the cached permissions
	for _, path := range []string{"/books", "/recs"} {
		if w := kim.get(path); w.Code != http.StatusOK {
			t.Errorf("allowed again, GET %s: %d", path, w.Code)
		}
	}
	if !strings.Contains(kim.get("/history").Body.String(), `href="/books"`) {
		t.Error("Books didn't come back to the menu")
	}
}

// The first release stored one "shelf" permission for books, games and
// comics; it still means all three.
func TestOldShelfPermission(t *testing.T) {
	s, _, st := newPermServer(t)
	ctx := context.Background()
	if err := st.SaveRole(ctx, store.Role{ID: "old", Name: "Old", Perms: []string{"shelf", "home"}}); err != nil {
		t.Fatal(err)
	}
	addAccount(t, st, "lee", "old", "lee-password-1")
	p := s.permsFor(ctx, "lee")
	if !p.can("books") || !p.can("games") || !p.can("comics") || !p.can("home") {
		t.Fatalf("old shelf role: %+v", p.has)
	}
	// A Member role saved by the first release loses For you.
	if err := st.SaveRole(ctx, store.Role{ID: roleMember, Name: "Member", Perms: []string{"shelf", "recs", "home"}}); err != nil {
		t.Fatal(err)
	}
	s.forgetPerms()
	addAccount(t, st, "max", roleMember, "max-password-1")
	if p := s.permsFor(ctx, "max"); p.can("recs") || !p.can("books") {
		t.Fatalf("old member role: %+v", p.has)
	}
}

// TestAutoApprove: with both switches on, titles and downloads in sections
// the person can see are approved at once; access requests, and titles in a
// section they can't see, still wait, and nothing is granted.
func TestAutoApprove(t *testing.T) {
	s, h, st := newPermServer(t)
	ctx := context.Background()
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.Denies = []string{"books"}
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	owner := signIn(t, h, "10.9.2.1", "admin", "s3cret-owner")
	owner.form("/requests/auto", url.Values{"on": {"1"}})
	owner.form("/people/kim", url.Values{"perms_form": {"1"}, "perm_books": {"deny"}, "auto_approve": {"1"}})
	if !s.autoApproveAll(ctx) || !s.autoApprovePerson(ctx, "kim") {
		t.Fatal("switches didn't save")
	}
	kim := signIn(t, h, "10.9.2.2", "kim", "kim-password-1")
	status := func(id int64) store.Request {
		rq, _ := st.GetRequest(ctx, id)
		if rq == nil {
			t.Fatalf("request %d missing", id)
		}
		return *rq
	}
	kim.form("/requests", url.Values{"kind": {"access"}, "perm": {"rate"}})
	kim.form("/requests", url.Values{"kind": {"access"}, "perm": {"settings"}})
	kim.form("/requests", url.Values{"kind": {"other"}, "title": {"Make me an admin"}})
	kim.form("/requests", url.Values{"kind": {"title"}, "title": {"Some Film (2020)"}})
	kim.form("/requests", url.Values{"kind": {"download"}, "title": {"A Book"}, "section": {"books"}})
	kim.form("/requests", url.Values{"kind": {"title"}, "title": {"Sneaky"}, "perm": {"settings"}})
	for id, want := range map[int64]string{1: "waiting", 2: "waiting", 3: "waiting", 4: "approved", 5: "waiting", 6: "approved"} {
		if got := status(id); got.Status != want {
			t.Errorf("request %d (%s %q): %s, want %s", id, got.Kind, got.Title, got.Status, want)
		}
	}
	if status(4).DecidedBy != autoBy {
		t.Error("an automatic approval isn't marked as one")
	}
	if status(6).Perm != "" {
		t.Error("a title request carried a permission")
	}
	if !strings.Contains(owner.get("/requests").Body.String(), "Approved automatically") {
		t.Error("the list doesn't say it was approved automatically")
	}
	p := s.permsFor(ctx, "kim")
	if p.can("rate") || p.can("settings") || p.can("books") || p.admin {
		t.Fatalf("auto-approve granted access: %+v", p.has)
	}
	a, _ = st.GetAccount(ctx, "kim")
	if len(a.Grants) != 0 || a.Role != roleMember {
		t.Fatalf("auto-approve changed the account: %+v", a)
	}
	// The server-side guard refuses an access request on its own.
	if ok, _ := s.approveAutomatically(ctx, store.Request{ID: 1, Kind: "access", Perm: "rate"}, "", p); ok {
		t.Fatal("approveAutomatically approved an access request")
	}
	// Switch off: titles wait again.
	owner.form("/requests/auto", url.Values{"on": {"0"}})
	owner.form("/people/kim", url.Values{"perms_form": {"1"}, "perm_books": {"deny"}})
	kim.form("/requests", url.Values{"kind": {"title"}, "title": {"Another Film"}})
	if got := status(7); got.Status != "waiting" {
		t.Fatalf("with the switches off: %s", got.Status)
	}
}

// TestRequestsSection: Requests can be taken away like any section.
func TestRequestsSection(t *testing.T) {
	_, h, st := newPermServer(t)
	ctx := context.Background()
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.Denies = []string{"requests"}
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	kim := signIn(t, h, "10.9.2.3", "kim", "kim-password-1")
	if w := kim.get("/requests"); w.Code != http.StatusForbidden {
		t.Fatalf("GET /requests: %d", w.Code)
	}
	if w := kim.form("/requests", url.Values{"kind": {"title"}, "title": {"x"}}); w.Code != http.StatusForbidden {
		t.Fatalf("POST /requests: %d", w.Code)
	}
	body := kim.get("/settings").Body.String()
	if strings.Contains(body, "Ask the admin for access") || strings.Contains(body, `href="/requests"`) {
		t.Error("someone without Requests is offered requests")
	}
	var got struct {
		Hidden []string `json:"hidden"`
	}
	json.Unmarshal(kim.do("GET", "/api/sections", nil, nil).Body.Bytes(), &got)
	if !slices.Contains(got.Hidden, "requests") {
		t.Errorf("/api/sections hidden = %v", got.Hidden)
	}
}

// TestPlexLibraryPermissions: a Plex library hidden by a role or for one
// person leaves the Library page, its lists, search and title pages.
func TestPlexLibraryPermissions(t *testing.T) {
	s, h, st := newPermServer(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO plex_items (server_id, rating_key, section_id, section_title, type, guid, title, seen_at) VALUES
			('srv', '1', '1', 'Movies', 'movie', 'plex://movie/a', 'Open Film', 1),
			('srv', '2', '2', 'Private', 'movie', 'plex://movie/b', 'Hidden Film', 1)`,
		`INSERT INTO media (id, kind, title, plex_guid, updated_at) VALUES
			(1, 'movie', 'Open Film', 'plex://movie/a', 1), (2, 'movie', 'Hidden Film', 'plex://movie/b', 1)`,
		`INSERT INTO plays (media_id, user, watched_at, source) VALUES (1, 'kim', 100, 'test'), (2, 'kim', 200, 'test')`,
		`INSERT INTO plex_lists (server_id, kind, owner, rating_key, section_id, title, seen_at) VALUES
			('srv', 'collection', '', 'c1', '2', 'Secret Set', 1)`,
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	if a, _ := st.GetAccount(ctx, "kim"); a != nil {
		a.PlexUser = "kim"
		a.Grants = []string{"history.everyone"}
		if err := st.UpdateAccount(ctx, *a); err != nil {
			t.Fatal(err)
		}
	}
	owner := signIn(t, h, "10.9.3.1", "admin", "s3cret-owner")
	// Libraries show on the People page, on for everyone at first.
	if body := owner.get("/people").Body.String(); !strings.Contains(body, "Plex libraries") || !strings.Contains(body, `value="plexlib:2" checked`) {
		t.Fatal("People page doesn't offer the Plex libraries, on by default")
	}
	kim := signIn(t, h, "10.9.3.2", "kim", "kim-password-1")
	if w := kim.get("/title/2"); w.Code != http.StatusOK {
		t.Fatalf("before hiding: %d", w.Code)
	}
	// The Member role hides Private.
	owner.form("/people/roles", url.Values{"id": {roleMember}, "perm": {"library", "history", "requests", "plexlib:1"}})
	s.forgetPerms()
	check := func(who string) {
		t.Helper()
		if w := kim.get("/title/2"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "This Plex library") || strings.Contains(w.Body.String(), "Private") {
			t.Errorf("%s: hidden title page: %d", who, w.Code)
		}
		if w := kim.get("/title/1"); w.Code != http.StatusOK {
			t.Errorf("%s: open title page: %d", who, w.Code)
		}
		lib := kim.get("/library?q=Film").Body.String()
		if strings.Contains(lib, "Hidden Film") || !strings.Contains(lib, "Open Film") || strings.Contains(lib, "Secret Set") || strings.Contains(lib, "Private") {
			t.Errorf("%s: Library page still shows the hidden library", who)
		}
		if w := kim.get("/library/lists/1"); w.Code != http.StatusNotFound {
			t.Errorf("%s: hidden collection: %d", who, w.Code)
		}
		if body := kim.do("GET", "/api/search?q=Film", nil, nil).Body.String(); strings.Contains(body, "Hidden Film") {
			t.Errorf("%s: search finds the hidden title", who)
		}
		if hist := kim.get("/history?user=kim").Body.String(); strings.Contains(hist, "Hidden Film") || !strings.Contains(hist, "Open Film") {
			t.Errorf("%s: history still shows the hidden library", who)
		}
	}
	check("role")
	if got := owner.get("/history?user=kim").Body.String(); !strings.Contains(got, "Hidden Film") {
		t.Error("the owner lost a play")
	}
	if got := owner.get("/library?q=Film").Body.String(); !strings.Contains(got, "Hidden Film") {
		t.Error("the owner lost a library")
	}
	// Kim's own setting can show it again, or hide it with the role allowing it.
	owner.form("/people/kim", url.Values{"perms_form": {"1"}, "perm_plexlib:2": {"allow"}, "perm_history.everyone": {"allow"}})
	if w := kim.get("/title/2"); w.Code != http.StatusOK {
		t.Fatalf("allowed for Kim: %d", w.Code)
	}
	owner.form("/people/roles", url.Values{"id": {roleMember}, "perm": {"library", "history", "requests", "plexlib:1", "plexlib:2"}})
	owner.form("/people/kim", url.Values{"perms_form": {"1"}, "perm_plexlib:2": {"deny"}, "perm_history.everyone": {"allow"}})
	check("person")
	// Asking for it and being approved brings it back.
	kim.form("/requests", url.Values{"kind": {"access"}, "perm": {"plexlib:2"}})
	owner.form("/requests/1/approve", nil)
	if w := kim.get("/title/2"); w.Code != http.StatusOK {
		t.Fatalf("after approval: %d", w.Code)
	}
}

// TestHiddenShow: a show only in a hidden Plex library is refused on its
// page and the apps' show API, and left out of search, Home's cards,
// Continue watching, Coming soon, For you and now playing. One also in an
// allowed library stays.
func TestHiddenShow(t *testing.T) {
	s, h, st := newPermServer(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO plex_items (server_id, rating_key, section_id, section_title, type, guid, title, seen_at) VALUES
			('srv', '1', '1', 'TV', 'show', 'plex://show/open', 'Open Show', 1),
			('srv', '2', '2', 'Kids', 'show', 'plex://show/secret', 'Secret Show', 1),
			('srv', '3', '2', 'Kids', 'show', 'plex://show/both', 'Both Show', 1),
			('srv', '4', '1', 'TV', 'show', 'plex://show/both', 'Both Show', 1),
			('srv', '5', '2', 'Kids', 'movie', 'plex://movie/m', 'Secret Movie', 1)`,
		`INSERT INTO media (id, kind, title, show_title, season, episode, updated_at) VALUES
			(1, 'episode', 'Pilot', 'Secret Show', 1, 1, 1), (2, 'episode', 'Pilot', 'Open Show', 1, 1, 1)`,
	} {
		if _, err := st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	addAccount(t, st, "kim", roleMember, "kim-password-1")
	a, _ := st.GetAccount(ctx, "kim")
	a.Denies = []string{"plexlib:2"}
	if err := st.UpdateAccount(ctx, *a); err != nil {
		t.Fatal(err)
	}
	kim := signIn(t, h, "10.9.4.2", "kim", "kim-password-1")
	if w := kim.get("/show?t=Secret+Show"); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "Kids") {
		t.Fatalf("hidden show page: %d", w.Code)
	}
	if w := kim.do("GET", "/api/show?t=Secret+Show", nil, nil); w.Code != http.StatusForbidden {
		t.Fatalf("hidden show API: %d", w.Code)
	}
	if w := kim.get("/show?t=Both+Show"); w.Code == http.StatusForbidden {
		t.Fatal("a show also in an allowed library was refused")
	}
	if w := kim.get("/show?t=Open+Show"); w.Code == http.StatusForbidden {
		t.Fatal("an open show was refused")
	}
	if body := kim.do("GET", "/api/search?q=Show", nil, nil).Body.String(); strings.Contains(body, "Secret Show") {
		t.Error("search finds the hidden show")
	}
	owner := signIn(t, h, "10.9.4.1", "admin", "s3cret-owner")
	if w := owner.get("/show?t=Secret+Show"); w.Code == http.StatusForbidden {
		t.Fatal("the owner was refused")
	}

	f := s.libFilterFor(ctx, s.permsFor(ctx, "kim"))
	if f == nil || !f.show("secret show") || f.show("Both Show") || f.show("Open Show") || !f.movie("Secret Movie", 0) {
		t.Fatalf("filter: %+v", f)
	}
	next := f.upNext(&core.UpNext{
		Episodes: []core.NextEpisode{{Show: "Secret Show"}, {Show: "Open Show"}},
		Movies:   []core.NextMovie{{Title: "Secret Movie"}, {Title: "Open Movie"}},
		Soon:     []core.ComingSoon{{Kind: "episode", Title: "Secret Show"}, {Kind: "movie", Title: "Open Movie"}},
	})
	if len(next.Episodes) != 1 || len(next.Movies) != 1 || len(next.Soon) != 1 || next.Episodes[0].Show != "Open Show" {
		t.Errorf("continue watching / coming soon: %+v", next)
	}
	cards := []any{
		&AddedCard{Items: []AddedRow{{Kind: "show", Title: "Secret Show"}, {Kind: "show", Title: "Open Show"}}},
		&ForYouCard{Items: []ForYouItem{{Rec: store.Rec{Kind: "show", Title: "Secret Show"}}, {Rec: store.Rec{Kind: "movie", Title: "Open Movie"}}}},
		&DroppedCard{Titles: []string{"Secret Show", "Open Show"}},
		&RatingsCard{Items: []RatedRow{{Kind: "episode", Show: "Secret Show"}, {Kind: "episode", Show: "Open Show"}}},
		&WeekCard{Days: []WeekDay{{Items: []calItem{{ComingSoon: core.ComingSoon{Kind: "episode", Title: "Secret Show"}}, {ComingSoon: core.ComingSoon{Kind: "episode", Title: "Open Show"}}}}}},
		&PickCard{Items: []PickItem{{WatchItem: store.WatchItem{Kind: "show", Title: "Secret Show"}}, {WatchItem: store.WatchItem{Kind: "show", Title: "Open Show"}}}},
	}
	for _, c := range cards {
		b, _ := json.Marshal(f.card(c))
		if strings.Contains(string(b), "Secret") || !strings.Contains(string(b), "Open") {
			t.Errorf("%T: %s", c, b)
		}
		if orig, _ := json.Marshal(c); !strings.Contains(string(orig), "Secret") {
			t.Errorf("%T: the shared card was changed", c)
		}
	}
	if recs := f.recs([]store.Rec{{Kind: "show", Title: "Secret Show"}, {Kind: "show", Title: "Open Show"}}); len(recs) != 1 {
		t.Errorf("For you: %+v", recs)
	}
}
