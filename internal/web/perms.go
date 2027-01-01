package web

import (
	"cmp"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Roles and permissions. The owner (ADMIN_USER) can always do everything.
// Everyone else has a role, a set of permissions, plus their own extra
// allows and denies. Every page, form and API route behind sign-in names
// the permission it needs in routePerms; a route that isn't listed is the
// owner's and admins' only, so a route added later is never open by mistake.

// Perm is one thing a person may be allowed to do.
type Perm struct {
	Key, Group, Label, Help string
	Member                  bool // in the Member role to start with
}

// Groups, in the order the People page shows them.
const (
	groupSections = "Sections"
	groupSee      = "See"
	groupDo       = "Do"
	groupAdmin    = "Run the app"
)

var allPerms = []Perm{
	// Sections: one each, keyed like the sections people can hide. A section
	// someone may not use is hidden for them everywhere, as if they hid it.
	{"watchlist", groupSections, "Watchlist", "See the watchlist.", true},
	{"calendar", groupSections, "Calendar", "What airs and releases soon.", true},
	{"recs", groupSections, "For you", "Suggestions of what to watch.", false},
	{"streaming", groupSections, "Streaming", "The Streaming page.", false},
	{"library", groupSections, "Library", "Browse the library, lists, search and title pages.", true},
	{"books", groupSections, "Books", "Books and audiobooks.", true},
	{"games", groupSections, "Games", "Games.", true},
	{"comics", groupSections, "Comics", "Comics.", true},
	{"requests", groupSections, "Requests", "Ask for things: a title to add, a download, or more access.", true},

	{"home", groupSee, "Home", "The Home page with their own totals.", true},
	{"history", groupSee, "Their own history", "Their plays and totals. Linked to a Plex person on the People page.", true},
	{"history.everyone", groupSee, "Everyone's history", "Other people's plays, totals and what they are watching now.", false},
	{"downloads.everyone", groupSee, "See everyone's downloads", "Who has downloaded what, on which device, and removing anyone's downloads.", false},

	{"appearance", groupDo, "Their own look", "Theme, Home layout and which sections they see. Only changes what they see.", true},
	{"watchlist.edit", groupDo, "Change the watchlist", "Add to and remove from the watchlist.", false},
	{"watched", groupDo, "Mark watched", "Mark and unmark things watched, check in, and remove plays.", false},
	{"rate", groupDo, "Rate titles", "Give titles a rating.", false},
	{"lists", groupDo, "Make lists", "Make, rename and delete lists.", false},
	{"download", groupDo, "Add to Sonarr and Radarr", "Send titles straight to Sonarr, Radarr or Seerr without asking.", false},
	{"offline", groupDo, "Download to watch offline", "Download films and episodes in Frontarr's apps, to watch with no connection.", true},

	{"requests.manage", groupAdmin, "Answer requests", "Approve or deny what people ask for.", false},
	{"people", groupAdmin, "People and roles", "Invite people and change anyone's role. Someone with this can make anyone an admin.", false},
	{"library.manage", groupAdmin, "Manage the library", "Refresh, archive and restore the library and playlists.", false},
	{"import", groupAdmin, "Imports", "Import history and files.", false},
	{"sync", groupAdmin, "Sync", "Send plays to Trakt and other services.", false},
	{"jobs", groupAdmin, "Jobs", "See and stop background jobs.", false},
	{"health", groupAdmin, "Health and backups", "Health checks and backups.", false},
	{"autodelete", groupAdmin, "Auto-delete", "What gets deleted, and when.", false},
	{"notifications", groupAdmin, "Notifications", "Where notices go, and which ones are sent.", false},
	{"frontarr", groupAdmin, "Frontarr", "Pair Frontarr and the things it uses.", false},
	{"upgrades", groupAdmin, "Search for releases", "The Search for releases buttons and Settings › Upgrades.", false},
	{"appupdates", groupAdmin, "App updates", "See every container Portainer runs, and update them.", false},
	{"settings", groupAdmin, "Settings", "Settings, setup, connections and encryption.", false},
}

var permByKey = func() map[string]Perm {
	m := map[string]Perm{}
	for _, p := range allPerms {
		m[p.Key] = p
	}
	return m
}()

// Built-in roles. Admin always has every permission and can't be changed.
const (
	roleAdmin  = "admin"
	roleMember = "member"
	// permAnyone: any signed-in person, whatever their role (their own
	// Security page, the app's who-am-I).
	permAnyone = "*"
)

// routePerms is what each route behind sign-in needs. permsTest checks that
// every registered route is here.
var routePerms = map[string]string{
	// Anyone signed in: their own sign-in, and the basics the apps need.
	"GET /security":                         permAnyone,
	"POST /security/totp/start":             permAnyone,
	"POST /security/totp/confirm":           permAnyone,
	"POST /security/totp/disable":           permAnyone,
	"POST /security/recovery":               permAnyone,
	"POST /security/passkeys/begin":         permAnyone,
	"POST /security/passkeys/finish":        permAnyone,
	"POST /security/passkeys/{id}/delete":   permAnyone,
	"POST /security/tokens":                 permAnyone,
	"POST /security/tokens/{hash}/delete":   permAnyone,
	"POST /security/sessions/others":        permAnyone,
	"POST /security/sessions/{hash}/delete": permAnyone,
	"POST /security/password":               permAnyone,
	"GET /api/me":                           permAnyone,
	"GET /art/{source}/{name}":              permAnyone,
	"GET /no-access":                        permAnyone,

	// Downloads to watch offline. Frontarr reports with the owner's key;
	// who sees and removes what is decided in offline.go.
	"POST /api/offline/sync":   "frontarr",
	"GET /api/offline/allowed": "frontarr",
	"GET /api/offline":         permAnyone,
	"POST /api/offline/remove": permAnyone,
	"POST /api/offline/keep":   permAnyone,
	"POST /downloads/remove":   permAnyone,
	"POST /downloads/keep":     permAnyone,
	"POST /api/offline/stop":   "people",
	"GET /downloads":           permAnyone,

	// Requests.
	"GET /requests":                       "requests",
	"POST /requests":                      "requests",
	"POST /requests/{id}/cancel":          "requests",
	"GET /api/requests":                   "requests",
	"POST /api/requests":                  "requests",
	"POST /api/requests/{id}/{do}":        "requests", // approve and deny check requests.manage
	"GET /api/audiobookshelf":             "books",
	"GET /api/audiobookshelf/{path...}":   "books",
	"POST /api/audiobookshelf/{path...}":  "books", // only the owner's place is written
	"PATCH /api/audiobookshelf/{path...}": "books",
	"POST /requests/{id}/approve":         "requests.manage",
	"POST /requests/auto":                 "requests.manage",
	"POST /requests/{id}/deny":            "requests.manage",

	// People and roles.
	"GET /people":                    "people",
	"POST /people/invite":            "people",
	"POST /people/invite/{id}/drop":  "people",
	"POST /people/{name}":            "people",
	"POST /people/{name}/reset":      "people",
	"POST /people/{name}/signout":    "people",
	"POST /people/{name}/delete":     "people",
	"POST /people/roles":             "people",
	"POST /people/roles/{id}/delete": "people",

	// Home.
	"GET /{$}":                "home",
	"GET /api/stats":          "history",
	"GET /api/reports":        "history",
	"GET /api/upnext":         "history",
	"GET /home/customize":     "appearance",
	"POST /home/layout":       "appearance",
	"POST /home/layout/reset": "appearance",
	"POST /home/card":         "appearance",

	// History.
	"GET /history":              "history",
	"GET /api/history":          "history",
	"GET /year":                 "history",
	"GET /year/{year}":          "history",
	"GET /api/export":           "history.everyone",
	"GET /api/now-playing":      "history.everyone",
	"POST /api/now-playing/end": "watched",
	"POST /plays/{id}/delete":   "watched",
	"GET /mark":                 "watched",
	"POST /mark":                "watched",
	"GET /api/mark/plan":        "watched",
	"POST /api/mark":            "watched",
	"GET /unmark":               "watched",
	"POST /unmark":              "watched",
	"GET /api/unmark/plan":      "watched",
	"POST /api/unmark":          "watched",
	"POST /checkin":             "watched",
	"POST /checkin/{id}/cancel": "watched",
	"POST /checkin/{id}/finish": "watched",
	"POST /show/drop":           "watched",
	"POST /api/show/drop":       "watched",

	// Watchlist and calendar.
	"GET /watchlist":              "watchlist",
	"POST /watchlist/add":         "watchlist.edit",
	"POST /api/watchlist/add":     "watchlist.edit",
	"POST /watchlist/{id}/remove": "watchlist.edit",
	"POST /watchlist/plex":        "watchlist.edit",
	"GET /calendar":               "calendar",
	"POST /calendar/link":         "settings",
	"POST /calendar/link/off":     "settings",

	// For you.
	"GET /recs":                   "recs",
	"GET /api/recs":               "recs",
	"POST /recs":                  "recs",
	"POST /recs/defaults":         "settings",
	"POST /recs/bulk":             "download",
	"POST /recs/unignore":         "download",
	"POST /recs/{id}/ignore":      "download",
	"POST /recs/{id}/watched":     "watched",
	"POST /recs/{id}/arr":         "download",
	"POST /recs/{id}/seerr":       "download",
	"POST /api/recs/{id}/ignore":  "download",
	"POST /api/recs/{id}/watched": "watched",
	"POST /api/recs/{id}/arr":     "download",
	"POST /api/recs/{id}/seerr":   "download",

	// Library, search and titles.
	"GET /library":                         "library",
	"GET /library/lists/{id}":              "library",
	"GET /library/lists/{id}/m3u":          "library",
	"GET /lists/{id}":                      "library",
	"GET /search":                          "library",
	"GET /api/search":                      "library",
	"GET /find":                            "library",
	"GET /show":                            "library",
	"GET /api/show":                        "library",
	"GET /title/{id}":                      "library",
	"GET /api/title/{id}":                  "library",
	"GET /item/{id}":                       "library",
	"GET /api/sections":                    "library",
	"POST /title/{id}/rate":                "rate",
	"GET /ratings/fill":                    "rate",
	"POST /ratings/fill":                   "rate",
	"POST /ratings/sync":                   "sync",
	"POST /lists":                          "lists",
	"POST /lists/{id}/rename":              "lists",
	"POST /lists/{id}/delete":              "lists",
	"POST /library/lists/{id}/copy":        "lists",
	"POST /library/lists/{id}/copy-ms":     "lists",
	"POST /library/arr":                    "download",
	"POST /library/refresh":                "library.manage",
	"POST /library/archive":                "library.manage",
	"GET /library/restore":                 "library.manage",
	"POST /library/restore/fields":         "library.manage",
	"POST /library/restore/from-backup":    "library.manage",
	"POST /library/restore/playlists":      "library.manage",
	"POST /library/restore/playlists-file": "library.manage",
	"GET /library/playlists/backup":        "library.manage",
	"GET /api/library/export":              "library.manage",

	// Books, games, comics.
	"GET /books":             "books",
	"GET /games":             "games",
	"GET /comics":            "comics",
	"GET /comics/{id}":       "comics",
	"POST /books/import":     "import",
	"POST /games/import":     "import",
	"POST /comics/import":    "import",
	"POST /books/sync":       "sync",
	"POST /games/sync":       "sync",
	"GET /api/books/export":  "import",
	"GET /api/games/export":  "import",
	"GET /api/comics/export": "import",

	// Streaming.
	"GET /streaming":                      "streaming",
	"GET /streaming/backtrackarr.user.js": "streaming",
	"POST /streaming/import":              "import",
	"POST /streaming/pull":                "import",

	// Look.
	"GET /appearance":          "appearance",
	"POST /appearance":         "appearance",
	"POST /appearance/look":    "appearance",
	"POST /appearance/preview": "appearance",
	"GET /appearance/export":   "appearance",
	"POST /sections":           "appearance",

	// Release searches and upgrades: the owner's.
	"POST /arr/search":              "upgrades",
	"POST /arr/search-all":          "upgrades",
	"POST /settings/upgrades":       "upgrades",
	"POST /settings/upgrades/apply": "upgrades",

	// Updating the *arr apps' containers.
	"GET /updates":          "appupdates",
	"POST /updates/app":     "appupdates",
	"POST /updates/go":      "appupdates",
	"POST /updates/check":   "appupdates",
	"POST /updates/trust":   "appupdates",
	"POST /updates/switch":  "appupdates",
	"GET /updates/backup":   "settings", // everything in a database
	"POST /updates/connect": "settings",

	// Imports and uploads.
	"GET /import":                "import",
	"POST /import":               "import",
	"POST /import/everything":    "import",
	"POST /import/plex":          "import",
	"POST /import/trakt":         "import",
	"POST /import/source/{name}": "import",
	"POST /upload/chunk":         "import",

	// Sync.
	"GET /sync":                    "sync",
	"POST /sync/{name}/connect":    "sync",
	"POST /sync/{name}/disconnect": "sync",
	"GET /sync/{name}/callback":    "sync",
	"POST /sync/{name}/push":       "sync",
	"POST /sync/{name}/retry":      "sync",

	// Jobs.
	"GET /jobs":                "jobs",
	"POST /jobs/clear":         "jobs",
	"POST /jobs/{id}/{action}": "jobs",

	// Health and backups.
	"GET /health":                        "health",
	"POST /health/check":                 "health",
	"POST /health/standard":              "health",
	"POST /health/versions/tidy":         "health",
	"POST /health/backups/check":         "health",
	"POST /health/backups/compress":      "health",
	"POST /health/backups/parts":         "health",
	"POST /health/backups/restore-parts": "health",
	"POST /backup":                       "health",
	"GET /api/plex/health":               "health",
	"GET /api/notices":                   "notifications",
	"GET /api/notices/center":            "notifications",
	"GET /api/notices/{id}":              "notifications",
	"POST /api/notices/{id}":             "notifications",
	"GET /notices":                       "notifications",
	"GET /notices/kinds":                 "notifications",
	"GET /notices/{id}":                  "notifications",
	"POST /notices/{id}/dismiss":         "notifications",
	"POST /notices/dismiss-all":          "notifications",
	"POST /notices/kind":                 "notifications",

	// Auto-delete.
	"GET /autodelete":                  "autodelete",
	"GET /autodelete/suggest":          "autodelete",
	"POST /autodelete/dvr":             "autodelete",
	"POST /autodelete/dvr-dupes":       "autodelete",
	"POST /autodelete/dvr-dupes/clean": "autodelete",
	"POST /autodelete/keep":            "autodelete",
	"POST /autodelete/now":             "autodelete",
	"POST /autodelete/rule":            "autodelete",
	"POST /autodelete/rules":           "autodelete",
	"POST /autodelete/run":             "autodelete",
	"POST /autodelete/settings":        "autodelete",
	"POST /autodelete/title":           "autodelete",
	"POST /api/autodelete":             "autodelete",

	// Notifications.
	"GET /notifications":                 "notifications",
	"POST /notifications":                "notifications",
	"POST /notifications/app/connect":    "notifications",
	"POST /notifications/arr/hook":       "notifications",
	"POST /notifications/channel":        "notifications",
	"POST /notifications/channel/remove": "notifications",
	// A connection can post to any address, so it takes more than Notifications.
	"POST /notifications/connection":        "settings",
	"POST /notifications/connection/remove": "settings",
	"POST /notifications/connection/test":   "settings",
	"POST /notifications/discord":           "notifications",
	"POST /notifications/discord/add":       "notifications",
	"POST /notifications/limits":            "notifications",
	"POST /notifications/mute":              "notifications",
	"POST /notifications/test":              "notifications",

	// Frontarr.
	"GET /frontarr/pair":                  "frontarr",
	"GET /frontarr/play":                  "frontarr",
	"POST /frontarr/addresses":            "frontarr",
	"POST /frontarr/invite":               "frontarr",
	"POST /frontarr/pair/{id}/{do}":       "frontarr",
	"GET /api/frontarr/addresses":         "frontarr",
	"POST /api/frontarr/addresses":        "frontarr",
	"GET /api/frontarr/autodelete":        "frontarr",
	"POST /api/frontarr/autodelete":       "frontarr",
	"GET /api/frontarr/backups":           "frontarr",
	"POST /api/frontarr/changed":          "frontarr",
	"GET /api/frontarr/lists":             "frontarr",
	"POST /api/frontarr/lists":            "frontarr",
	"POST /api/frontarr/lists/{id}/items": "frontarr",
	"GET /api/frontarr/notify/channels":   "frontarr",
	"POST /api/frontarr/notify/channels":  "frontarr",
	"POST /api/frontarr/notify":           "frontarr",
	"GET /api/frontarr/refresh":           "frontarr",
	"POST /api/frontarr/refresh":          "frontarr",
	"GET /api/frontarr/status":            "frontarr",
	"POST /api/frontarr/watching":         "frontarr",
	"POST /api/frontarr/ask":              "frontarr",
	"GET /api/arr/shared":                 "frontarr",
	"POST /api/arr/shared":                "frontarr",
	// The *arr apps through here, for Frontarr's screens (frontarr_arr.go).
	"GET /api/frontarr/arr/{slot}/{path...}":    "frontarr",
	"POST /api/frontarr/arr/{slot}/{path...}":   "frontarr",
	"PUT /api/frontarr/arr/{slot}/{path...}":    "frontarr",
	"DELETE /api/frontarr/arr/{slot}/{path...}": "frontarr",
	"PATCH /api/frontarr/arr/{slot}/{path...}":  "frontarr",
	"GET /api/frontarr/autodelete/waiting":      "frontarr",
	"POST /api/frontarr/autodelete/keep":        "frontarr",
	"POST /api/frontarr/watched":                "frontarr",

	// Explore and where watches go, for Frontarr and the apps.
	"GET /api/explore/sources":    "library",
	"GET /api/explore":            "library",
	"GET /api/explore/scores":     "library",
	"POST /api/explore/request":   "download",
	"POST /api/explore/watchlist": "watchlist.edit",
	"GET /api/sync/status":        "history",
	"POST /api/sync/{name}/retry": "sync",

	// Settings, setup, connections, encryption.
	"GET /settings":                       "settings",
	"POST /settings":                      "settings",
	"POST /settings/adopt":                "settings",
	"GET /settings/ai-models":             "settings",
	"POST /settings/ai-models/refresh":    "settings",
	"POST /settings/apps/remove":          "settings",
	"POST /settings/arr-options":          "settings",
	"POST /settings/autosave":             "settings",
	"POST /settings/export":               "settings",
	"POST /settings/import":               "settings",
	"POST /settings/password":             "settings",
	"POST /settings/people":               "settings",
	"POST /settings/people/combine":       "settings",
	"POST /settings/throttle/clear":       "settings",
	"GET /settings/dangerous":             "settings",
	"POST /settings/dangerous/dedupe":     "settings",
	"POST /settings/dangerous/purge":      "settings",
	"GET /setup":                          "settings",
	"POST /setup/address/test":            "settings",
	"POST /setup/app":                     "settings",
	"POST /setup/app/options":             "settings",
	"GET /setup/arr/hooks":                "settings",
	"POST /setup/arr/hooks":               "settings",
	"POST /setup/plex/check":              "settings",
	"POST /setup/plex/choose":             "settings",
	"POST /setup/plex/people":             "settings",
	"POST /setup/plex/start":              "settings",
	"POST /setup/plex/status":             "settings",
	"POST /setup/scan":                    "settings",
	"POST /setup/streaming":               "settings",
	"GET /connections":                    "settings",
	"POST /connections/test":              "settings",
	"POST /connections/test-all":          "settings",
	"GET /encryption":                     "settings",
	"POST /encryption/drive/connect":      "settings",
	"POST /encryption/drive/disconnect":   "settings",
	"POST /encryption/recovery-saved":     "settings",
	"POST /encryption/remove-unencrypted": "settings",
}

// routeMux is a ServeMux that remembers its routes, so a test can walk them.
type routeMux struct {
	*http.ServeMux
	patterns []string
}

func newRouteMux() *routeMux { return &routeMux{ServeMux: http.NewServeMux()} }

func (m *routeMux) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.HandleFunc(pattern, h)
}

func (m *routeMux) Handle(pattern string, h http.Handler) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.Handle(pattern, h)
}

// ---------- who may do what ----------

// permSet is what one person may do.
type permSet struct {
	user       string
	owner      bool // the owner, or anyone with the Admin role
	admin      bool
	has        map[string]bool
	plexUser   string // their own plays
	shown      string
	hiddenLibs map[string]bool // Plex libraries hidden from them, by id
}

func (p permSet) can(perm string) bool {
	if perm == permAnyone {
		return p.user != ""
	}
	if p.admin {
		return true
	}
	return p.has[perm]
}

// groupLibraries holds one permission per Plex library. A library is shown
// unless a role or a person's own setting hides it, so new libraries and
// roles from before this existed keep showing everything. A role stores
// what it hides as "nolib:<id>".
const groupLibraries = "Plex libraries"

const libPrefix, roleHidesLib = "plexlib:", "nolib:"

// everyPerm is allPerms plus one permission per Plex library.
func (s *Server) everyPerm(ctx context.Context) []Perm {
	out := slices.Clone(allPerms)
	libs, _ := s.st.PlexLibraries(ctx)
	for _, l := range libs {
		out = append(out, Perm{Key: libPrefix + l.ID, Group: groupLibraries, Label: l.Title,
			Help: "The " + l.Title + " library in Plex: browsing it, its lists, search and title pages.", Member: true})
	}
	return out
}

// knownPerm finds a permission, Plex libraries included.
func (s *Server) knownPerm(ctx context.Context, key string) (Perm, bool) {
	if p, ok := permByKey[key]; ok {
		return p, true
	}
	if strings.HasPrefix(key, libPrefix) {
		for _, p := range s.everyPerm(ctx) {
			if p.Key == key {
				return p, true
			}
		}
	}
	return Perm{}, false
}

// libHidden says whether a Plex library is hidden from the person.
func (p permSet) libHidden(id string) bool { return !p.admin && p.hiddenLibs[id] }

func (p permSet) hiddenLibList() []string {
	if p.admin {
		return nil
	}
	out := make([]string, 0, len(p.hiddenLibs))
	for id := range p.hiddenLibs {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

// mediaHidden: every Plex library that holds the title is hidden from them.
// A title the archive doesn't place in any library stays visible.
func (s *Server) mediaHidden(ctx context.Context, p permSet, mediaID int64) bool {
	if p.admin || len(p.hiddenLibs) == 0 {
		return false
	}
	libs, err := s.st.MediaLibraries(ctx, mediaID)
	if err != nil || len(libs) == 0 {
		return false
	}
	for _, id := range libs {
		if !p.hiddenLibs[id] {
			return false
		}
	}
	return true
}

func permsIn(ctx context.Context) permSet {
	p, _ := ctx.Value(permKey{}).(permSet)
	return p
}

// canMap is what templates see as .Can.
func (p permSet) canMap() map[string]bool {
	m := map[string]bool{}
	for _, x := range allPerms {
		m[x.Key] = p.can(x.Key)
	}
	m["admin"] = p.admin
	m["owner"] = p.owner
	return m
}

type permCache struct {
	mu  sync.Mutex
	set map[string]permSet
}

func (s *Server) forgetPerms() {
	s.perms.mu.Lock()
	s.perms.set = nil
	s.perms.mu.Unlock()
	s.st.ForgetHidden() // totals worked out for what someone couldn't see
}

// defaultRoles are made the first time roles are read.
func defaultRoles() []store.Role {
	var member []string
	for _, p := range allPerms {
		if p.Member {
			member = append(member, p.Key)
		}
	}
	return []store.Role{{ID: roleMember, Name: "Member", Perms: member}}
}

// roles returns every role: Admin first (fixed), then the saved ones.
func (s *Server) roles(ctx context.Context) ([]store.Role, error) {
	saved, err := s.st.Roles(ctx)
	if err != nil {
		return nil, err
	}
	if len(saved) == 0 {
		for _, r := range defaultRoles() {
			if err := s.st.SaveRole(ctx, r); err != nil {
				return nil, err
			}
		}
		saved = defaultRoles()
	}
	for i := range saved { // the first release had one "shelf" for all three
		if j := slices.Index(saved[i].Perms, "shelf"); j >= 0 {
			saved[i].Perms = append(slices.Delete(saved[i].Perms, j, j+1), "books", "games", "comics")
			if saved[i].ID == roleMember { // and gave Members For you, which is no longer a default
				saved[i].Perms = slices.DeleteFunc(saved[i].Perms, func(k string) bool { return k == "recs" })
			}
			if err := s.st.SaveRole(ctx, saved[i]); err != nil {
				return nil, err
			}
		}
	}
	// Everyone could download before it was a permission: every role keeps it.
	if v, _ := s.st.GetKV(ctx, offlineRolesKey); v == "" {
		for i := range saved {
			if !slices.Contains(saved[i].Perms, "offline") {
				saved[i].Perms = append(saved[i].Perms, "offline")
				if err := s.st.SaveRole(ctx, saved[i]); err != nil {
					return nil, err
				}
			}
		}
		if err := s.st.SetKV(ctx, offlineRolesKey, "1"); err != nil {
			return nil, err
		}
	}
	all := make([]string, 0, len(allPerms))
	for _, p := range allPerms {
		all = append(all, p.Key)
	}
	return append([]store.Role{{ID: roleAdmin, Name: "Admin", Perms: all}}, saved...), nil
}

func (s *Server) isOwner(ctx context.Context, user string) bool {
	return user != "" && user == s.cfg.AdminUser
}

// permsFor works out what a signed-in person may do. An unknown or disabled
// person may do nothing.
func (s *Server) permsFor(ctx context.Context, user string) permSet {
	if user == "" {
		if !s.authEnabled(ctx) { // sign-in is off: whoever is here is the owner
			return permSet{user: cmp.Or(s.cfg.AdminUser, "admin"), owner: true, admin: true, shown: s.cfg.AdminUser}
		}
		return permSet{}
	}
	if s.isOwner(ctx, user) {
		return permSet{user: user, owner: true, admin: true, shown: user}
	}
	s.perms.mu.Lock()
	if p, ok := s.perms.set[user]; ok {
		s.perms.mu.Unlock()
		return p
	}
	s.perms.mu.Unlock()
	p := s.loadPerms(ctx, user)
	s.perms.mu.Lock()
	if s.perms.set == nil {
		s.perms.set = map[string]permSet{}
	}
	s.perms.set[user] = p
	s.perms.mu.Unlock()
	return p
}

func (s *Server) loadPerms(ctx context.Context, user string) permSet {
	a, err := s.st.GetAccount(ctx, user)
	if err != nil || a == nil || a.Disabled {
		return permSet{}
	}
	p := permSet{user: a.Name, has: map[string]bool{}, plexUser: a.PlexUser, shown: a.Shown()}
	if a.Role == roleAdmin {
		p.admin = true
		return p
	}
	roles, err := s.roles(ctx)
	if err != nil {
		return permSet{}
	}
	for _, r := range roles {
		if r.ID == a.Role {
			for _, k := range r.Perms {
				p.has[k] = true
			}
		}
	}
	for _, k := range a.Grants {
		p.has[k] = true
	}
	for _, k := range a.Denies {
		delete(p.has, k)
	}
	roleHides := map[string]bool{}
	for k := range p.has {
		if id, ok := strings.CutPrefix(k, roleHidesLib); ok {
			roleHides[id] = true
			delete(p.has, k)
		}
	}
	libs, _ := s.st.PlexLibraries(ctx)
	for _, l := range libs {
		k, shown := libPrefix+l.ID, !roleHides[l.ID]
		if slices.Contains(a.Grants, k) {
			shown = true
		}
		if slices.Contains(a.Denies, k) {
			shown = false
		}
		if shown {
			p.has[k] = true
		} else {
			delete(p.has, k)
			if p.hiddenLibs == nil {
				p.hiddenLibs = map[string]bool{}
			}
			p.hiddenLibs[l.ID] = true
		}
	}
	if p.has["shelf"] { // the first release had one permission for all three
		delete(p.has, "shelf")
		for _, k := range []string{"books", "games", "comics"} {
			if !slices.Contains(a.Denies, k) {
				p.has[k] = true
			}
		}
	}
	return p
}

type permKey struct{}

func permsOf(r *http.Request) permSet {
	p, _ := r.Context().Value(permKey{}).(permSet)
	return p
}

// noPlexUser matches nobody's plays: a person not linked to anyone sees none.
const noPlexUser = "\x00nobody"

// gate checks the route's permission and keeps people to their own plays.
// It runs after guard, so the person is known.
func (s *Server) gate(admin *routeMux, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		p := s.permsFor(ctx, currentAuth(r).User)
		_, pattern := admin.Handler(r)
		if pattern == "" { // not found or wrong method: the mux answers
			next.ServeHTTP(w, r)
			return
		}
		need, listed := routePerms[pattern]
		if !listed {
			need = roleAdmin // not listed: admins only
		}
		ok := p.admin || (listed && p.can(need))
		if !ok {
			s.forbidden(w, r, need)
			return
		}
		if !p.admin && !p.can("history.everyone") {
			r = ownPlaysOnly(r, p)
		}
		if frontarrCalls(pattern) && r.Header.Get("Authorization") != "" {
			s.frontarrHeard(ctx)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), permKey{}, p)))
	})
}

// ownPlaysOnly sets ?user= (and a posted user) to the person's own Plex
// name, so "All users" and anyone else's name both mean them.
func ownPlaysOnly(r *http.Request, p permSet) *http.Request {
	own := p.plexUser
	if own == "" {
		own = noPlexUser
	}
	r2 := r.Clone(r.Context())
	q := r2.URL.Query()
	q.Set("user", own)
	r2.URL.RawQuery = q.Encode()
	if r2.Method == http.MethodPost && strings.HasPrefix(r2.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		if err := r2.ParseForm(); err == nil && r2.PostForm.Has("user") {
			r2.PostForm.Set("user", own)
			r2.Form.Set("user", own)
		}
	}
	return r2
}

// forbidden answers a route the person may not use: a page that says so,
// with a button to ask for it, or a 403 for apps and forms.
func (s *Server) forbidden(w http.ResponseWriter, r *http.Request, need string) {
	if wantsHTML(r) {
		w.WriteHeader(http.StatusForbidden)
		p := s.permsFor(r.Context(), currentAuth(r).User)
		data := M{"Title": "No access", "Need": need, "Path": r.URL.Path, "CanAsk": p.can("requests")}
		if perm, ok := s.knownPerm(r.Context(), need); ok {
			data["NeedLabel"] = perm.Label
			if perm.Group == groupLibraries {
				data["NeedLabel"] = "This Plex library" // its name stays hidden too
			}
		}
		s.render(withThemeUser(w, r), "noaccess", data)
		return
	}
	if wantsJSON(r) || strings.HasPrefix(r.URL.Path, "/api/") {
		jsonError(w, http.StatusForbidden, "You don't have access to this. Ask the admin for it on the Requests page.")
		return
	}
	http.Error(w, "You don't have access to this. Ask the admin for it on the Requests page.", http.StatusForbidden)
}

func (s *Server) noAccessPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, "noaccess", M{"Title": "No access", "Need": r.URL.Query().Get("need")})
}

// denyRules lists, for the page's script, the routes this person may not
// use, so their buttons and links are taken off the page.
func (s *Server) denyRules(p permSet, admin *routeMux) []denyRule {
	if p.admin || admin == nil {
		return nil
	}
	var out []denyRule
	for _, pat := range admin.patterns {
		need, listed := routePerms[pat]
		if listed && p.can(need) {
			continue
		}
		method, path, ok := strings.Cut(pat, " ")
		if !ok {
			continue
		}
		out = append(out, denyRule{M: method, Re: patternRegexp(path)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Re < out[j].Re })
	return out
}

type denyRule struct {
	M  string `json:"m"`
	Re string `json:"re"`
}

var wildcard = regexp.MustCompile(`\{[^}]*\}`)

// patternRegexp turns "/lists/{id}/delete" into ^/lists/[^/]+/delete$.
func patternRegexp(path string) string {
	if strings.HasSuffix(path, "{$}") {
		path = strings.TrimSuffix(path, "{$}")
	}
	parts := wildcard.Split(path, -1)
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	return "^" + strings.Join(parts, "[^/]+") + "$"
}

// people lists who can sign in, for the pickers: the owner first.
func (s *Server) accountNames(ctx context.Context) []string {
	out := []string{s.cfg.AdminUser}
	as, _ := s.st.Accounts(ctx)
	for _, a := range as {
		out = append(out, a.Name)
	}
	return out
}

// plainPath is a local path for a redirect after a form.
func plainPath(v string) string {
	u, err := url.Parse(v)
	if err != nil || u.Host != "" {
		return "/"
	}
	return safeNext(u.RequestURI())
}

// limitToOwn takes other people out of a page's data for someone who may
// only see their own plays: the person pickers list just them.
func (s *Server) limitToOwn(p permSet, data M) {
	if p.user == "" || p.can("history.everyone") {
		return
	}
	if _, ok := data["Users"]; ok && p.plexUser == "" {
		data["Unlinked"] = true
	}
	if users, ok := data["Users"].([]store.NameCount); ok {
		var own []store.NameCount
		for _, u := range users {
			if u.Name == p.plexUser {
				own = append(own, u)
			}
		}
		data["Users"] = own
	}
	if _, ok := data["Checkins"]; ok {
		data["Checkins"] = nil
	}
}
