package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/auth"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// People who sign in: invites, the join page, the People page with roles,
// and requests. The owner is set in the config and is never changed here.

const inviteTTL = 7 * 24 * time.Hour

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,31}$`)

func (s *Server) routesAccounts(root *http.ServeMux, admin *routeMux) {
	root.HandleFunc("GET /join/{code}", s.joinPage)
	root.HandleFunc("POST /join/{code}", s.joinSubmit)
	admin.HandleFunc("GET /people", s.peoplePage)
	admin.HandleFunc("POST /people/invite", s.inviteCreate)
	admin.HandleFunc("POST /people/invite/{id}/drop", s.inviteDrop)
	admin.HandleFunc("POST /people/{name}", s.personSave)
	admin.HandleFunc("POST /people/{name}/reset", s.personReset)
	admin.HandleFunc("POST /people/{name}/signout", s.personSignOut)
	admin.HandleFunc("POST /people/{name}/delete", s.personDelete)
	admin.HandleFunc("POST /people/roles", s.roleSave)
	admin.HandleFunc("POST /people/roles/{id}/delete", s.roleDelete)
	admin.HandleFunc("POST /security/password", s.ownPassword)
	admin.HandleFunc("GET /no-access", s.noAccessPage)
	admin.HandleFunc("GET /requests", s.requestsPage)
	admin.HandleFunc("POST /requests", s.requestCreate)
	admin.HandleFunc("POST /requests/{id}/cancel", s.requestCancel)
	admin.HandleFunc("POST /requests/{id}/approve", func(w http.ResponseWriter, r *http.Request) { s.requestDecide(w, r, "approved") })
	admin.HandleFunc("POST /requests/{id}/deny", func(w http.ResponseWriter, r *http.Request) { s.requestDecide(w, r, "denied") })
	admin.HandleFunc("POST /requests/auto", s.requestsAutoSave)
	admin.HandleFunc("GET /api/requests", s.apiRequests)
	admin.HandleFunc("POST /api/requests", s.requestCreate)
}

// checkPassword signs in the owner or an account. Account names ignore case.
func (s *Server) checkPassword(ctx context.Context, name, password string) (string, bool) {
	if subtle.ConstantTimeCompare([]byte(name), []byte(s.cfg.AdminUser)) == 1 {
		return name, s.cfg.AdminPassword != "" && auth.CheckPassword(s.cfg.AdminPassword, password)
	}
	if !s.authEnabled(ctx) {
		return "", false
	}
	a, err := s.st.GetAccount(ctx, strings.ToLower(name))
	if err != nil || a == nil || a.Disabled || a.Password == "" {
		return "", false
	}
	return a.Name, auth.CheckPassword(a.Password, password)
}

func (s *Server) anyAccounts(ctx context.Context) bool {
	if !s.authEnabled(ctx) {
		return false
	}
	as, _ := s.st.Accounts(ctx)
	return len(as) > 0
}

func (s *Server) anyPasskeys(ctx context.Context) bool {
	for _, n := range s.accountNames(ctx) {
		if s.hasPasskeys(ctx, n) {
			return true
		}
	}
	return false
}

func (s *Server) anyPasskeysFor(ctx context.Context, rpID string) bool {
	for _, n := range s.accountNames(ctx) {
		ps, _ := s.st.Passkeys(ctx, n)
		for _, p := range ps {
			if p.RPID == rpID {
				return true
			}
		}
	}
	return false
}

func me(r *http.Request) string { return currentAuth(r).User }

// ---------- invites and joining ----------

type inviteRow struct {
	store.Invite
	RoleName string
	Link     string // only right after it is made
}

func (s *Server) inviteCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.authEnabled(ctx) {
		s.flash(w, r, "/people", "Turn on sign-in first: set ADMIN_PASSWORD, or add a passkey on Security. Until then anyone can open BackTrackarr, so invites can't work.")
		return
	}
	role := r.FormValue("role")
	if !s.roleExists(ctx, role) {
		role = roleMember
	}
	if role == roleAdmin && !permsOf(r).admin {
		s.flash(w, r, "/people", "Only an admin can invite another admin.")
		return
	}
	days, _ := strconv.Atoi(r.FormValue("days"))
	if days < 1 || days > 30 {
		days = int(inviteTTL.Hours() / 24)
	}
	code := auth.Token(18)
	in := store.Invite{CodeHash: store.HashSecret(code), Role: role, PlexUser: strings.TrimSpace(r.FormValue("plex_user")),
		Note: cutText(strings.TrimSpace(r.FormValue("note")), 80), ExpiresAt: time.Now().Add(time.Duration(days) * 24 * time.Hour).Unix()}
	if err := s.st.AddInvite(ctx, in); err != nil {
		s.fail(w, err)
		return
	}
	s.log.Info("invite made", "by", me(r), "role", role)
	s.showLinkOnce(w, r, s.baseURL(r)+"/join/"+code, in.Note, false)
}

func (s *Server) inviteDrop(w http.ResponseWriter, r *http.Request) {
	if err := s.st.DeleteInvite(r.Context(), r.PathValue("id")); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/people", "Invite cancelled: its link no longer works.")
}

// personReset makes a link that lets the person choose a new password. It
// also clears their authenticator, passkeys and sessions, for a lost phone.
func (s *Server) personReset(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, ok := s.editable(w, r)
	if !ok {
		return
	}
	code := auth.Token(18)
	if err := s.st.AddInvite(ctx, store.Invite{CodeHash: store.HashSecret(code), Role: a.Role, ResetFor: a.Name,
		ExpiresAt: time.Now().Add(2 * 24 * time.Hour).Unix()}); err != nil {
		s.fail(w, err)
		return
	}
	s.showLinkOnce(w, r, s.baseURL(r)+"/join/"+code, "New password for "+a.Shown(), true)
}

func (s *Server) joinData(r *http.Request, in *store.Invite, msg string) M {
	data := M{"Title": "Join", "Bare": true, "Error": msg, "Code": r.PathValue("code")}
	if in != nil {
		data["Reset"] = in.ResetFor
		data["Note"] = in.Note
	}
	return data
}

func (s *Server) joinPage(w http.ResponseWriter, r *http.Request) {
	in, err := s.st.OpenInvite(r.Context(), store.HashSecret(r.PathValue("code")))
	if err != nil {
		s.fail(w, err)
		return
	}
	if in == nil {
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "join", M{"Title": "Join", "Bare": true, "Gone": true})
		return
	}
	s.render(w, "join", s.joinData(r, in, ""))
}

func (s *Server) joinSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "cross-site request blocked", http.StatusForbidden)
		return
	}
	ip := s.clientIP(r)
	if blocked, _ := s.signin.limiter.Blocked(ip); blocked {
		http.Error(w, "too many failed attempts, try again later", http.StatusTooManyRequests)
		return
	}
	hash := store.HashSecret(r.PathValue("code"))
	in, err := s.st.OpenInvite(ctx, hash)
	if err != nil {
		s.fail(w, err)
		return
	}
	if in == nil {
		s.signin.limiter.Fail(ip)
		w.WriteHeader(http.StatusNotFound)
		s.render(w, "join", M{"Title": "Join", "Bare": true, "Gone": true})
		return
	}
	name := strings.ToLower(strings.TrimSpace(r.FormValue("username")))
	if in.ResetFor != "" {
		name = in.ResetFor
	}
	pw, pw2 := r.FormValue("password"), r.FormValue("password2")
	again := func(msg string) {
		w.WriteHeader(http.StatusBadRequest)
		data := s.joinData(r, in, msg)
		data["Username"] = name
		data["Display"] = r.FormValue("display")
		s.render(w, "join", data)
	}
	switch {
	case in.ResetFor == "" && !validName.MatchString(name):
		again("Pick a username of 2 to 32 letters or numbers (dots, dashes and underscores are fine too), starting with a letter or number.")
		return
	case in.ResetFor == "" && strings.EqualFold(name, s.cfg.AdminUser):
		again("That username is taken. Try another.")
		return
	case len(pw) < 10:
		again("Use a password of at least 10 characters.")
		return
	case pw != pw2:
		again("The two passwords don't match.")
		return
	}
	hashPW, err := auth.HashPassword(pw)
	if err != nil {
		s.fail(w, err)
		return
	}
	if in.ResetFor != "" {
		if ok, err := s.st.UseInvite(ctx, hash, name); err != nil || !ok {
			again("This link was just used.")
			return
		}
		if err := s.st.ResetMFA(ctx, name); err != nil {
			s.fail(w, err)
			return
		}
		if err := s.st.SetAccountPassword(ctx, name, hashPW); err != nil {
			s.fail(w, err)
			return
		}
		s.log.Info("password reset by link", "user", name)
	} else {
		a := store.Account{Name: name, Display: cutText(strings.TrimSpace(r.FormValue("display")), 40), Password: hashPW, Role: in.Role, PlexUser: in.PlexUser}
		if err := s.st.CreateAccount(ctx, a); err == store.ErrNameTaken {
			again("That username is taken. Try another.")
			return
		} else if err != nil {
			s.fail(w, err)
			return
		}
		if ok, err := s.st.UseInvite(ctx, hash, name); err != nil || !ok {
			_ = s.st.DeleteAccount(ctx, name)
			again("This invite was just used by someone else.")
			return
		}
		s.log.Info("person joined", "user", name, "role", in.Role)
		s.eng.Notify(core.Notice{Event: "request", Title: a.Shown() + " joined BackTrackarr", Description: "They used an invite and made their sign-in.", URL: "/people"})
	}
	s.forgetPerms()
	if err := s.startSession(w, r, name, true); err != nil {
		s.fail(w, err)
		return
	}
	s.signin.limiter.Reset(ip)
	back(w, r, "/security?welcome=1")
}

// ownPassword lets a person change their own password.
func (s *Server) ownPassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := me(r)
	if user == s.cfg.AdminUser {
		s.flash(w, r, "/security", "Change the owner's password on the Settings page.")
		return
	}
	if _, ok := s.checkPassword(ctx, user, r.FormValue("current")); !ok {
		s.signin.limiter.Fail(s.clientIP(r))
		s.renderSecurity(w, r, M{"PasswordError": "Your current password wasn't right."})
		return
	}
	pw := r.FormValue("password")
	if len(pw) < 10 || pw != r.FormValue("password2") {
		s.renderSecurity(w, r, M{"PasswordError": "Use at least 10 characters, and type the same new password twice."})
		return
	}
	h, err := auth.HashPassword(pw)
	if err != nil {
		s.fail(w, err)
		return
	}
	if err := s.st.SetAccountPassword(ctx, user, h); err != nil {
		s.fail(w, err)
		return
	}
	_, _ = s.st.DeleteAuthSessionsExcept(ctx, user, currentAuth(r).SessionID)
	s.flash(w, r, "/security", "Password changed. You're still signed in here; everywhere else was signed out.")
}

// ---------- the People page ----------

type personRow struct {
	store.Account
	Owner    bool
	Self     bool
	RoleName string
	TOTP     bool
	Passkeys int
	Groups   []permGroup
	Auto     bool // their title and download requests are approved automatically
}

type permRow struct {
	Perm
	FromRole bool
	State    string // "" (as the role says), allow, deny
	Final    bool
}

type permGroup struct {
	Name  string
	Perms []permRow
}

func (s *Server) roleExists(ctx context.Context, id string) bool {
	roles, _ := s.roles(ctx)
	for _, r := range roles {
		if r.ID == id {
			return true
		}
	}
	return false
}

func groupPerms(rows []permRow) []permGroup {
	var out []permGroup
	for _, g := range []string{groupSections, groupLibraries, groupSee, groupDo, groupAdmin} {
		pg := permGroup{Name: g}
		for _, p := range rows {
			if p.Group == g {
				pg.Perms = append(pg.Perms, p)
			}
		}
		if len(pg.Perms) > 0 {
			out = append(out, pg)
		}
	}
	return out
}

type roleRow struct {
	store.Role
	Fixed  bool
	Groups []permGroup
	People int
}

func (s *Server) renderPeople(w http.ResponseWriter, r *http.Request, extra M) {
	ctx := r.Context()
	roles, err := s.roles(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	every := s.everyPerm(ctx)
	roleName := map[string]string{}
	rolePerms := map[string]map[string]bool{}
	for _, ro := range roles {
		roleName[ro.ID] = ro.Name
		rolePerms[ro.ID] = map[string]bool{}
		for _, k := range ro.Perms {
			rolePerms[ro.ID][k] = true
		}
	}
	accounts, err := s.st.Accounts(ctx)
	if err != nil {
		s.fail(w, err)
		return
	}
	counts := map[string]int{}
	people := []personRow{{Account: store.Account{Name: s.cfg.AdminUser, Role: roleAdmin}, Owner: true, Self: me(r) == s.cfg.AdminUser, RoleName: "Owner",
		TOTP: s.totpEnabled(ctx, s.cfg.AdminUser)}}
	if ps, _ := s.st.Passkeys(ctx, s.cfg.AdminUser); ps != nil {
		people[0].Passkeys = len(ps)
	}
	for _, a := range accounts {
		counts[a.Role]++
		row := personRow{Account: a, Self: a.Name == me(r), RoleName: roleName[a.Role], TOTP: s.totpEnabled(ctx, a.Name), Auto: s.autoApprovePerson(ctx, a.Name)}
		ps, _ := s.st.Passkeys(ctx, a.Name)
		row.Passkeys = len(ps)
		grants, denies := map[string]bool{}, map[string]bool{}
		for _, k := range a.Grants {
			grants[k] = true
		}
		for _, k := range a.Denies {
			denies[k] = true
		}
		final := s.permsFor(ctx, a.Name)
		var perms []permRow
		for _, p := range every {
			fromRole := a.Role == roleAdmin || rolePerms[a.Role][p.Key]
			if id, ok := strings.CutPrefix(p.Key, libPrefix); ok {
				fromRole = a.Role == roleAdmin || !rolePerms[a.Role][roleHidesLib+id]
			}
			pr := permRow{Perm: p, FromRole: fromRole, Final: final.can(p.Key)}
			if grants[p.Key] {
				pr.State = "allow"
			} else if denies[p.Key] {
				pr.State = "deny"
			}
			perms = append(perms, pr)
		}
		row.Groups = groupPerms(perms)
		people = append(people, row)
	}
	var roleRows []roleRow
	for _, ro := range roles {
		has := map[string]bool{}
		for _, k := range ro.Perms {
			has[k] = true
		}
		var rows []permRow
		for _, p := range every {
			on := has[p.Key]
			if id, ok := strings.CutPrefix(p.Key, libPrefix); ok {
				on = ro.ID == roleAdmin || !has[roleHidesLib+id]
			}
			rows = append(rows, permRow{Perm: p, Final: on})
		}
		roleRows = append(roleRows, roleRow{Role: ro, Fixed: ro.ID == roleAdmin, Groups: groupPerms(rows), People: counts[ro.ID]})
	}
	invites, _ := s.st.Invites(ctx)
	var inviteRows []inviteRow
	for _, in := range invites {
		inviteRows = append(inviteRows, inviteRow{Invite: in, RoleName: cmpOrRole(roleName, in.Role)})
	}
	plexUsers, _ := s.visibleUsers(ctx)
	var newRolePerms []permRow
	for _, p := range every {
		newRolePerms = append(newRolePerms, permRow{Perm: p, Final: p.Member})
	}
	data := M{"Title": "People", "Nav": "people", "People": people, "Roles": roleRows, "Invites": inviteRows,
		"PlexUsers": plexUsers, "NewRole": groupPerms(newRolePerms), "AuthEnabled": s.authEnabled(ctx), "Flash": takeFlash(w, r)}
	for k, v := range extra {
		data[k] = v
	}
	s.render(w, "accounts", data)
}

func cmpOrRole(names map[string]string, id string) string {
	if n := names[id]; n != "" {
		return n
	}
	return id
}

func (s *Server) peoplePage(w http.ResponseWriter, r *http.Request) {
	extra := M{}
	if c, err := r.Cookie(newLinkCookie); err == nil {
		s.setCookie(w, r, newLinkCookie, "", 0) // shown once
		if v, err := url.QueryUnescape(c.Value); err == nil {
			if parts := strings.SplitN(v, "\n", 3); len(parts) == 3 {
				extra["Reset"], extra["NewNote"], extra["NewLink"] = parts[0] == "1", parts[1], parts[2]
			}
		}
	}
	s.renderPeople(w, r, extra)
}

// newLinkCookie carries a just-made link to the People page for one view,
// so refreshing the page can't make another link.
const newLinkCookie = "bt_newlink"

func (s *Server) showLinkOnce(w http.ResponseWriter, r *http.Request, link, note string, reset bool) {
	flag := "0"
	if reset {
		flag = "1"
	}
	s.setCookie(w, r, newLinkCookie, url.QueryEscape(flag+"\n"+strings.ReplaceAll(note, "\n", " ")+"\n"+link), time.Minute)
	if wantsJSON(r) {
		writeJSON(w, M{"ok": true, "link": link})
		return
	}
	back(w, r, "/people#new-link")
}

// editable finds the account named in the path that this person may change:
// not the owner, and not themself (so nobody locks themself out or raises
// their own access). Only admins change admins.
func (s *Server) editable(w http.ResponseWriter, r *http.Request) (*store.Account, bool) {
	name := r.PathValue("name")
	if name == s.cfg.AdminUser {
		s.flash(w, r, "/people", "The owner's sign-in is set in the app's settings and can't be changed here.")
		return nil, false
	}
	if name == me(r) {
		s.flash(w, r, "/people", "You can't change your own role or access. Ask another admin.")
		return nil, false
	}
	a, err := s.st.GetAccount(r.Context(), name)
	if err != nil || a == nil {
		s.flash(w, r, "/people", "That person no longer exists.")
		return nil, false
	}
	if a.Role == roleAdmin && !permsOf(r).admin {
		s.flash(w, r, "/people", "Only an admin can change another admin.")
		return nil, false
	}
	return a, true
}

func (s *Server) personSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, ok := s.editable(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	if role := r.FormValue("role"); role != "" && s.roleExists(ctx, role) {
		if role == roleAdmin && !permsOf(r).admin {
			s.flash(w, r, "/people", "Only an admin can make someone an admin.")
			return
		}
		a.Role = role
	}
	if r.Form.Has("plex_user") {
		a.PlexUser = strings.TrimSpace(r.FormValue("plex_user"))
	}
	if r.Form.Has("display") {
		a.Display = cutText(strings.TrimSpace(r.FormValue("display")), 40)
	}
	if r.Form.Has("perms_form") {
		auto := ""
		if r.FormValue("auto_approve") == "1" {
			auto = "1"
		}
		if err := s.st.SetKV(ctx, autoApprovePersonKey+a.Name, auto); err != nil {
			s.fail(w, err)
			return
		}
		a.Grants, a.Denies = nil, nil
		for _, p := range s.everyPerm(ctx) {
			switch r.FormValue("perm_" + p.Key) {
			case "allow":
				a.Grants = append(a.Grants, p.Key)
			case "deny":
				a.Denies = append(a.Denies, p.Key)
			}
		}
	}
	if v := r.FormValue("disabled"); v != "" {
		a.Disabled = v == "1"
	}
	if err := s.st.UpdateAccount(ctx, *a); err != nil {
		s.fail(w, err)
		return
	}
	if a.Disabled {
		_ = s.st.SignOutEverywhere(ctx, a.Name)
	}
	s.forgetPerms()
	s.log.Info("person changed", "user", a.Name, "by", me(r), "role", a.Role, "disabled", a.Disabled)
	s.flash(w, r, "/people#p-"+a.Name, "Saved "+a.Shown()+".")
}

func (s *Server) personSignOut(w http.ResponseWriter, r *http.Request) {
	a, ok := s.editable(w, r)
	if !ok {
		return
	}
	if err := s.st.SignOutEverywhere(r.Context(), a.Name); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/people#p-"+a.Name, a.Shown()+" is signed out everywhere. Their app tokens still work; remove the person to stop those too.")
}

func (s *Server) personDelete(w http.ResponseWriter, r *http.Request) {
	a, ok := s.editable(w, r)
	if !ok {
		return
	}
	if err := s.st.DeleteAccount(r.Context(), a.Name); err != nil {
		s.fail(w, err)
		return
	}
	_ = s.st.SetKV(r.Context(), autoApprovePersonKey+a.Name, "")
	s.forgetPerms()
	s.log.Info("person removed", "user", a.Name, "by", me(r))
	s.flash(w, r, "/people", a.Shown()+" was removed and can no longer sign in. Their plays stay.")
}

var roleIDChars = regexp.MustCompile(`[^a-z0-9]+`)

func (s *Server) roleSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	id := r.FormValue("id")
	name := cutText(strings.TrimSpace(r.FormValue("name")), 40)
	if id == roleAdmin {
		s.flash(w, r, "/people#roles", "Admin can always do everything; it can't be changed.")
		return
	}
	if id == "" {
		if name == "" {
			s.flash(w, r, "/people#roles", "Give the new role a name.")
			return
		}
		id = strings.Trim(roleIDChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
		if id == "" || id == roleAdmin || s.roleExists(ctx, id) {
			id += "-" + strconv.FormatInt(time.Now().Unix()%100000, 36)
		}
	} else if !s.roleExists(ctx, id) {
		s.flash(w, r, "/people#roles", "That role no longer exists.")
		return
	}
	if name == "" {
		roles, _ := s.roles(ctx)
		for _, ro := range roles {
			if ro.ID == id {
				name = ro.Name
			}
		}
	}
	var perms []string
	for _, k := range r.Form["perm"] {
		if _, ok := permByKey[k]; ok {
			perms = append(perms, k)
		}
	}
	for _, p := range s.everyPerm(ctx) { // a role keeps the libraries it hides
		if id, ok := strings.CutPrefix(p.Key, libPrefix); ok && !slices.Contains(r.Form["perm"], p.Key) {
			perms = append(perms, roleHidesLib+id)
		}
	}
	sort.Strings(perms)
	if err := s.st.SaveRole(ctx, store.Role{ID: id, Name: name, Perms: perms}); err != nil {
		s.fail(w, err)
		return
	}
	s.forgetPerms()
	s.flash(w, r, "/people#role-"+id, "Saved the "+name+" role.")
}

func (s *Server) roleDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == roleAdmin || id == roleMember {
		s.flash(w, r, "/people#roles", "Admin and Member are built in and stay. You can change what Member can do.")
		return
	}
	if err := s.st.DeleteRole(r.Context(), id, roleMember); err != nil {
		s.fail(w, err)
		return
	}
	s.forgetPerms()
	s.flash(w, r, "/people#roles", "Role removed. Anyone who had it is now a Member.")
}

// ---------- requests ----------

var requestKinds = []struct{ Key, Label, Hint string }{
	{"title", "A movie or show to add", "Its name and year, or a link from IMDb, TMDB or TVDB."},
	{"download", "A download", "What, and anything about the version you want."},
	{"access", "More access", "Pick what you'd like to be able to do."},
	{"other", "Something else", "Tell the admin what you need."},
}

func requestKindLabel(k string) string {
	for _, rk := range requestKinds {
		if rk.Key == k {
			return rk.Label
		}
	}
	return k
}

type requestRow struct {
	store.Request
	KindLabel, PermLabel, Who string
	Mine                      bool
}

func (s *Server) requestsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := permsOf(r)
	manage := p.can("requests.manage")
	who := me(r)
	if manage {
		who = ""
	}
	list, err := s.st.Requests(ctx, who, 200)
	if err != nil {
		s.fail(w, err)
		return
	}
	names := map[string]string{s.cfg.AdminUser: s.cfg.AdminUser}
	if as, err := s.st.Accounts(ctx); err == nil {
		for _, a := range as {
			names[a.Name] = a.Shown()
		}
	}
	var rows []requestRow
	for _, rq := range list {
		row := requestRow{Request: rq, KindLabel: requestKindLabel(rq.Kind), Who: cmpOrRole(names, rq.User), Mine: rq.User == me(r)}
		if pm, ok := s.knownPerm(r.Context(), rq.Perm); ok {
			row.PermLabel = pm.Label
		}
		rows = append(rows, row)
	}
	var askable []Perm
	for _, pm := range allPerms {
		if !p.can(pm.Key) && pm.Group != groupAdmin {
			askable = append(askable, pm)
		}
	}
	data := M{"Title": "Requests", "Nav": "requests", "Requests": rows, "Manage": manage, "Kinds": requestKinds, "Askable": askable,
		"Flash": takeFlash(w, r), "Kind": r.URL.Query().Get("kind"), "AskTitle": r.URL.Query().Get("title"), "AskPerm": r.URL.Query().Get("perm"),
		"AskSection": r.URL.Query().Get("section"), "AutoAll": s.autoApproveAll(ctx), "AutoBy": autoBy}
	s.render(w, "requests", data)
}

// nameFromLink turns a title given as a link into its name, and keeps the
// link in the detail. Anything else comes back as it was.
func (s *Server) nameFromLink(ctx context.Context, title, detail string) (string, string) {
	name, link := s.eng.TitleFromLink(ctx, title)
	if name == "" {
		return title, detail
	}
	if !strings.Contains(detail, link) {
		detail = cutText(strings.TrimSpace(detail+"\n"+link), 2000)
	}
	return cutText(name, 200), detail
}

// nameLinkRequests names the waiting requests that still show a bare link or
// id: made before links were read, or while TMDB didn't answer.
func (s *Server) nameLinkRequests(ctx context.Context) {
	list, err := s.st.Requests(ctx, "", 200)
	if err != nil {
		return
	}
	for _, r := range list {
		if r.Status != "waiting" || r.Kind == "access" {
			continue
		}
		if title, detail := s.nameFromLink(ctx, r.Title, r.Detail); title != r.Title {
			_ = s.st.RenameRequest(ctx, r.ID, title, detail)
		}
	}
}

func (s *Server) requestCreate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Kind    string `json:"kind"`
		Title   string `json:"title"`
		Detail  string `json:"detail"`
		Perm    string `json:"perm"`
		Section string `json:"section"`
	}
	asJSON := strings.HasPrefix(r.Header.Get("Content-Type"), "application/json")
	if asJSON {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
			jsonError(w, http.StatusBadRequest, "bad request body")
			return
		}
	} else {
		in.Kind, in.Title, in.Detail, in.Perm, in.Section = r.FormValue("kind"), r.FormValue("title"), r.FormValue("detail"), r.FormValue("perm"), r.FormValue("section")
	}
	in.Title = cutText(strings.TrimSpace(in.Title), 200)
	in.Detail = cutText(strings.TrimSpace(in.Detail), 2000)
	if requestKindLabel(in.Kind) == in.Kind {
		in.Kind = "other"
	}
	if in.Kind == "access" {
		pm, ok := s.knownPerm(ctx, in.Perm)
		if !ok {
			in.Perm = ""
		} else if in.Title == "" {
			in.Title = pm.Label
		}
	} else {
		in.Perm = ""
	}
	// A link to IMDb, TMDB or TVDB (or their short ones) works as the name.
	if in.Kind != "access" {
		in.Title, in.Detail = s.nameFromLink(ctx, in.Title, in.Detail)
	}
	if in.Title == "" {
		msg := "Say what you'd like."
		if asJSON {
			jsonError(w, http.StatusBadRequest, msg)
		} else {
			s.flash(w, r, "/requests", msg)
		}
		return
	}
	// A few at a time is plenty; this keeps a script from flooding Discord.
	if mine, _ := s.st.Requests(ctx, me(r), 50); waitingCount(mine) >= 20 {
		msg := "You have 20 requests waiting already. Wait for some answers first."
		if asJSON {
			jsonError(w, http.StatusTooManyRequests, msg)
		} else {
			s.flash(w, r, "/requests", msg)
		}
		return
	}
	rq := store.Request{User: me(r), Kind: in.Kind, Title: in.Title, Detail: in.Detail, Perm: in.Perm}
	id, err := s.st.AddRequest(ctx, rq)
	if err != nil {
		s.fail(w, err)
		return
	}
	rq.ID = id
	auto := false
	if permsOf(r).admin && rq.Perm == "" {
		// An admin's own request needs nobody's answer. It grants nothing:
		// an admin can do everything already.
		if auto, err = s.st.DecideRequest(ctx, rq.ID, "approved", "", autoBy); err != nil {
			s.fail(w, err)
			return
		}
	} else if s.autoApproveOn(ctx, me(r)) && autoApprovable(rq, in.Section, permsOf(r)) {
		auto, err = s.approveAutomatically(ctx, rq, in.Section, permsOf(r))
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	who := permsOf(r).shown
	if who == "" {
		who = me(r)
	}
	n := core.Notice{Event: "request", Title: who + " asked for " + strings.ToLower(requestKindLabel(in.Kind)[:1]) + requestKindLabel(in.Kind)[1:],
		Description: in.Title, URL: "/requests", Dedupe: fmt.Sprint("request-", id), Person: me(r)}
	if auto {
		n.Title += " (approved automatically)"
	}
	if in.Detail != "" {
		n.Fields = append(n.Fields, [2]string{"Note", cutText(in.Detail, 500)})
	}
	s.eng.Notify(n)
	if asJSON {
		writeJSON(w, M{"ok": true, "id": id, "approved": auto})
		return
	}
	if auto {
		s.flash(w, r, "/requests", "Sent, and approved automatically.")
		return
	}
	s.flash(w, r, "/requests", "Sent. You'll see the answer here.")
}

func waitingCount(rs []store.Request) int {
	n := 0
	for _, r := range rs {
		if r.Status == "waiting" {
			n++
		}
	}
	return n
}

func (s *Server) requestCancel(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.st.CancelRequest(r.Context(), id, me(r)); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/requests", "Request taken back.")
}

func (s *Server) requestDecide(w http.ResponseWriter, r *http.Request, status string) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	msg, err := s.decideRequest(r, id, status, r.FormValue("answer"))
	if err != nil && !errors.Is(err, errRequestGone) {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/requests", msg)
}

// errRequestGone: the request was deleted or answered already.
var errRequestGone = errors.New("request gone")

// decideRequest approves or turns down a request and says so. Approving a
// request for access gives the permission to the person who asked.
func (s *Server) decideRequest(r *http.Request, id int64, status, answer string) (string, error) {
	ctx := r.Context()
	rq, err := s.st.GetRequest(ctx, id)
	if err != nil || rq == nil {
		return "That request no longer exists.", errRequestGone
	}
	answer = cutText(strings.TrimSpace(answer), 500)
	if ok, err := s.st.DecideRequest(ctx, id, status, answer, me(r)); err != nil {
		return "", err
	} else if !ok {
		return "Someone already answered that request.", errRequestGone
	}
	msg := "Approved."
	if status == "denied" {
		msg = "Denied."
	}
	// Approving access gives it: the permission is added to the person.
	if status == "approved" && rq.Kind == "access" && rq.Perm != "" && rq.User != s.cfg.AdminUser {
		if a, _ := s.st.GetAccount(ctx, rq.User); a != nil {
			if pm, ok := s.knownPerm(r.Context(), rq.Perm); ok && (permsOf(r).admin || pm.Group != groupAdmin) {
				a.Denies = without(a.Denies, rq.Perm)
				if !s.permsFor(ctx, a.Name).can(rq.Perm) {
					a.Grants = append(without(a.Grants, rq.Perm), rq.Perm)
				}
				if err := s.st.UpdateAccount(ctx, *a); err != nil {
					return "", err
				}
				s.forgetPerms()
				msg = "Approved: " + a.Shown() + " can now use " + pm.Label + "."
			}
		}
	}
	verb := map[string]string{"approved": "approved", "denied": "turned down"}[status]
	n := core.Notice{Event: "request", Title: "Request " + verb + ": " + rq.Title, Description: answer, URL: "/requests", Person: rq.User}
	s.eng.Notify(n)
	return msg, nil
}

func without(list []string, v string) []string {
	var out []string
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}

// apiRequests lists your own requests, or with all=1 everyone's for those
// who answer them, with what can be asked for.
func (s *Server) apiRequests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := permsOf(r)
	manage := p.can("requests.manage")
	who := me(r)
	if manage && r.URL.Query().Get("all") == "1" {
		who = ""
	}
	list, err := s.st.Requests(ctx, who, 200)
	if err != nil {
		s.fail(w, err)
		return
	}
	names := map[string]string{s.cfg.AdminUser: s.cfg.AdminUser}
	if as, err := s.st.Accounts(ctx); err == nil {
		for _, a := range as {
			names[a.Name] = a.Shown()
		}
	}
	items := []apiRequestRow{}
	for _, rq := range list {
		row := apiRequestRow{Request: rq, KindLabel: requestKindLabel(rq.Kind), Who: cmpOrRole(names, rq.User), Mine: rq.User == me(r)}
		if strings.HasPrefix(rq.Perm, libPrefix) && !p.can(rq.Perm) {
			row.Title = "" // a hidden library's name never shows
		} else if pm, ok := s.knownPerm(ctx, rq.Perm); ok {
			row.PermLabel = pm.Label
		}
		items = append(items, row)
	}
	kinds := []M{}
	for _, k := range requestKinds {
		kinds = append(kinds, M{"key": k.Key, "label": k.Label, "hint": k.Hint})
	}
	askable := []M{}
	for _, pm := range allPerms {
		if !p.can(pm.Key) && pm.Group != groupAdmin {
			askable = append(askable, M{"key": pm.Key, "label": pm.Label})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"items": items, "manage": manage, "kinds": kinds, "askable": askable, "auto": s.autoApproveOn(ctx, me(r))})
}

func cutText(v string, n int) string {
	if len(v) <= n {
		return v
	}
	for n > 0 && !utf8Start(v[n]) {
		n--
	}
	return v[:n]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// ---------- auto-approve ----------

// Auto-approve is only ever for content: a title to add or a download, in a
// section the person may already use. Anything that would change what
// someone may do (more access, a section, a role) always waits for a person
// to answer it, whatever the switches say.

const (
	autoApproveKey       = "requests|auto"
	autoApprovePersonKey = "requests|auto|" // + account name
	autoBy               = "automatically"
)

// contentKinds are the only kinds that can be approved automatically.
var contentKinds = map[string]bool{"title": true, "download": true}

func (s *Server) autoApproveAll(ctx context.Context) bool {
	v, _ := s.st.GetKV(ctx, autoApproveKey)
	return v == "1"
}

func (s *Server) autoApprovePerson(ctx context.Context, user string) bool {
	v, _ := s.st.GetKV(ctx, autoApprovePersonKey+user)
	return v == "1"
}

func (s *Server) autoApproveOn(ctx context.Context, user string) bool {
	return s.autoApproveAll(ctx) || s.autoApprovePerson(ctx, user)
}

// autoApprovable says whether a request may be approved without a person:
// content only, never a permission, and only in a section the person may
// use already (movies and shows are in Library).
func autoApprovable(rq store.Request, section string, p permSet) bool {
	if !contentKinds[rq.Kind] || rq.Perm != "" || p.user == "" {
		return false
	}
	if section == "" {
		section = "library"
	}
	known := false
	for _, sec := range sections {
		if sec.Key == section {
			known = true
		}
	}
	return known && section != "requests" && p.can(section) && p.can("requests")
}

// approveAutomatically marks a content request approved. It refuses, on its
// own, anything autoApprovable refuses, so no switch can ever grant access:
// it never touches accounts, roles or permissions.
func (s *Server) approveAutomatically(ctx context.Context, rq store.Request, section string, p permSet) (bool, error) {
	if !autoApprovable(rq, section, p) {
		return false, nil
	}
	return s.st.DecideRequest(ctx, rq.ID, "approved", "", autoBy)
}

func (s *Server) requestsAutoSave(w http.ResponseWriter, r *http.Request) {
	v := ""
	if r.FormValue("on") == "1" {
		v = "1"
	}
	if err := s.st.SetKV(r.Context(), autoApproveKey, v); err != nil {
		s.fail(w, err)
		return
	}
	msg := "Requests wait for you again."
	if v == "1" {
		msg = "Requests for titles and downloads are now approved automatically. Requests for more access still wait for you."
	}
	s.flash(w, r, "/requests", msg)
}
