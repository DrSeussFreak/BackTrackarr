package config

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
)

// App is one outside app or service and the settings that belong to it, so
// pages can say which app a setting is for, and remove an app in one go.
type App struct {
	ID, Name, Does string
	Keys           []string
	Fixed          bool // can't be removed from the list (Plex)
}

var fixedApps = []App{
	{ID: "plex", Name: "Plex", Does: "Your plays, library and people", Fixed: true, Keys: []string{"PLEX_URL", "PLEX_TOKEN", "PLEX_POLL_SECONDS",
		"SCROBBLE_USERS", "PRIVATE_LIBRARIES", "PLEX_ARCHIVE_MINUTES", "PLEX_WATCH_SCAN_SECONDS", "PLEX_ALL_USERS", "PLEX_ALLOW_WRITES", "PLEX_WATCHLIST_PUSH"}},
	{ID: "trakt", Name: "Trakt", Does: "Sends your plays there and pulls new ones", Keys: []string{"TRAKT_CLIENT_ID", "TRAKT_CLIENT_SECRET"}},
	{ID: "simkl", Name: "Simkl", Does: "Sends your plays there and pulls new ones", Keys: []string{"SIMKL_CLIENT_ID"}},
	{ID: "floppy", Name: "Floppy", Does: "Sends your plays there and imports history", Keys: []string{"FLOPPY_URL", "FLOPPY_TOKEN"}},
	{ID: "crosswatch", Name: "CrossWatch", Does: "Imports history and ratings, and gets a copy of Plex's webhooks", Keys: []string{"CROSSWATCH_URL", "CROSSWATCH_TOKEN"}},
	{ID: "tautulli", Name: "Tautulli", Does: "Imports Plex history", Keys: []string{"TAUTULLI_URL", "TAUTULLI_API_KEY"}},
	{ID: "plekt", Name: "Plekt", Does: "Imports history", Keys: []string{"PLEKT_URL", "PLEKT_API_KEY"}},
	{ID: "mdblist", Name: "MDBList", Does: "Sends plays and ratings, reads your lists", Keys: []string{"MDBLIST_ENABLED", "MDBLIST_API_KEY"}},
	{ID: "kodi", Name: "Kodi", Does: "Reads what you watched", Keys: []string{"KODI_ENABLED", "KODI_URL", "KODI_USER", "KODI_PASSWORD"}},
	{ID: "listenbrainz", Name: "ListenBrainz", Does: "Sends music plays there", Keys: []string{"LISTENBRAINZ_ENABLED", "LISTENBRAINZ_TOKEN"}},
	{ID: "anilist", Name: "AniList", Does: "Updates your anime progress", Keys: []string{"ANILIST_ENABLED", "ANILIST_TOKEN"}},
	{ID: "myanimelist", Name: "MyAnimeList", Does: "Updates your anime progress", Keys: []string{"MAL_ENABLED", "MAL_CLIENT_ID", "MAL_CLIENT_SECRET"}},
	{ID: "frontarr", Name: "Frontarr", Does: "Play in Frontarr, and Frontarr shows suggestions from here", Keys: []string{"FRONTARR_URL", "FRONTARR_AWAY_URL", "FRONTARR_API_KEY"}},
	{ID: "lidarr", Name: "Lidarr", Does: "Album releases on the Calendar", Keys: []string{"LIDARR_URL", "LIDARR_API_KEY"}},
	{ID: "readarr", Name: "Readarr", Does: "Book releases on the Calendar", Keys: []string{"READARR_URL", "READARR_API_KEY"}},
	{ID: "mylar", Name: "Mylar3", Does: "New comic issues on the Calendar", Keys: []string{"MYLAR_URL", "MYLAR_API_KEY"}},
	{ID: "prowlarr", Name: "Prowlarr", Does: "Indexer problems on Health", Keys: []string{"PROWLARR_URL", "PROWLARR_API_KEY"}},
	{ID: "bazarr", Name: "Bazarr", Does: "Missing subtitles on Health", Keys: []string{"BAZARR_URL", "BAZARR_API_KEY"}},
	{ID: "sabnzbd", Name: "SABnzbd", Does: "Its download notices on Notifications", Keys: []string{"SABNZBD_URL", "SABNZBD_API_KEY"}},
	{ID: "portainer", Name: "Portainer", Does: "Shows and updates your containers, on App updates", Keys: []string{"PORTAINER_URL", "PORTAINER_API_KEY"}},
	{ID: "seerr", Name: "Jellyseerr or Overseerr", Does: "The Request button", Keys: []string{"SEERR_URL", "SEERR_API_KEY"}},
	{ID: "tmdb", Name: "TMDB", Does: "Artwork, details and where to watch", Keys: []string{"TMDB_API_KEY", "STREAMING_REGION", "MY_STREAMING_SERVICES"}},
	{ID: "omdb", Name: "OMDb", Does: "IMDb and Rotten Tomatoes ratings", Keys: []string{"OMDB_API_KEY"}},
	{ID: "claude", Name: "Claude", Does: "AI recommendations", Keys: []string{"ANTHROPIC_API_KEY", "CLAUDE_MODEL"}},
	{ID: "gemini", Name: "Gemini", Does: "AI recommendations", Keys: []string{"GEMINI_API_KEY", "GEMINI_MODEL", "AI_ORDER"}},
	{ID: "openai", Name: "OpenAI", Does: "AI recommendations", Keys: []string{"OPENAI_API_KEY", "OPENAI_MODEL"}},
	{ID: "audiobookshelf", Name: "Audiobookshelf", Does: "Reads what you listened to", Keys: []string{"AUDIOBOOKSHELF_URL", "AUDIOBOOKSHELF_TOKEN"}},
	{ID: "komga", Name: "Komga", Does: "Reads your comics and books", Keys: []string{"KOMGA_URL", "KOMGA_API_KEY"}},
	{ID: "kavita", Name: "Kavita", Does: "Reads your comics and books", Keys: []string{"KAVITA_URL", "KAVITA_API_KEY"}},
	{ID: "hardcover", Name: "Hardcover", Does: "Reads your books", Keys: []string{"HARDCOVER_TOKEN"}},
	{ID: "openlibrary", Name: "Open Library", Does: "Reads your reading log", Keys: []string{"OPENLIBRARY_USER"}},
	{ID: "googlebooks", Name: "Google Books", Does: "Book covers and descriptions", Keys: []string{"GOOGLE_BOOKS_API_KEY"}},
	{ID: "comicvine", Name: "Comic Vine", Does: "Comic covers and descriptions", Keys: []string{"COMICVINE_API_KEY"}},
	{ID: "steam", Name: "Steam", Does: "Reads your games", Keys: []string{"STEAM_API_KEY", "STEAM_ID"}},
	{ID: "retroachievements", Name: "RetroAchievements", Does: "Reads your retro games", Keys: []string{"RETROACHIEVEMENTS_USER", "RETROACHIEVEMENTS_API_KEY"}},
	{ID: "romm", Name: "RomM", Does: "Reads your games", Keys: []string{"ROMM_URL", "ROMM_TOKEN"}},
	{ID: "gdrive", Name: "Google Drive", Does: "Keeps encrypted backups", Keys: []string{"GDRIVE_CLIENT_ID", "GDRIVE_CLIENT_SECRET", "GDRIVE_FOLDER", "GDRIVE_KEEP"}},
}

// sharedSettings belong to more than one app, or to something that isn't
// connected with an address or key. Everything else is BackTrackarr's own.
var sharedSettings = map[string]string{
	"TRACKER_PULL_MINUTES": "Trakt and Simkl", "TRACKER_PULL_USER": "Trakt and Simkl",
	"RELAY_URLS": "Webhook relays", "WEBHOOK_URLS": "JSON webhooks",
	"CLZ_IMPORT_DIR": "CLZ Comics", "PLEZY_BUTTONS": "Plezy",
	"AI_INCLUDE_ADULT": "Claude and Gemini", "REC_REFRESH_HOURS": "Gemini",
	"ARR_ARCHIVE_HOURS": "Sonarr, Radarr, Whisparr",
}

// OwnSetting is the name shown for a setting no outside app is behind.
const OwnSetting = "BackTrackarr"

var (
	appsOnce sync.Once
	appsList []App
	appNames map[string]string // setting -> app name
)

// Apps lists every app BackTrackarr can connect, numbered servers included.
func Apps() []App {
	appsOnce.Do(func() {
		does := map[string]string{"SONARR": "Archives your shows, requests and auto-delete", "RADARR": "Archives your movies, requests and auto-delete",
			"WHISPARR": "Archives its library", "JELLYFIN": "Copies Plex playlists there", "EMBY": "Copies Plex playlists there",
			"LIDARR": "Frontarr uses it through here", "READARR": "Frontarr uses it through here", "MYLAR": "Frontarr uses it through here", "PROWLARR": "Frontarr uses it through here", "BAZARR": "Frontarr uses it through here"}
		byID := map[string]int{}
		appsList = append(appsList, fixedApps...)
		for i, a := range appsList { // Lidarr and the like: listed above, copies added below
			byID[a.ID] = i
			appsList[i].Keys = slices.Clone(a.Keys)
		}
		for _, s := range Settings() {
			if s.Instance == "" {
				continue
			}
			prefix := s.Instance
			if s.Number > 1 {
				prefix += "_" + string(rune('0'+s.Number))
			}
			id := strings.ToLower(prefix)
			i, ok := byID[id]
			if !ok {
				name := s.Instance[:1] + strings.ToLower(s.Instance[1:])
				if s.Number > 1 {
					name += " " + string(rune('0'+s.Number))
				}
				i = len(appsList)
				byID[id] = i
				appsList = append(appsList, App{ID: id, Name: name, Does: does[s.Instance]})
			}
			if !slices.Contains(appsList[i].Keys, s.Key) {
				appsList[i].Keys = append(appsList[i].Keys, s.Key)
			}
		}
		appNames = map[string]string{}
		for k, v := range sharedSettings {
			appNames[k] = v
		}
		for _, a := range appsList {
			for _, k := range a.Keys {
				appNames[k] = a.Name
			}
		}
	})
	return appsList
}

// AppName says which app a setting is for.
func AppName(key string) string {
	Apps()
	if n := appNames[key]; n != "" {
		return n
	}
	return OwnSetting
}

// Connected is an app that has an address, key or sign-in name saved now, or
// one webhook address that belongs to no known app.
type Connected struct {
	App
	Uses   []string // what is saved for it, without any secret
	hooks  []hook
	lookup []Setting
}

type hook struct {
	key string // RELAY_URLS or WEBHOOK_URLS
	url string
}

// Hooks is how many webhook addresses removing this also removes.
func (c Connected) Hooks() int { return len(c.hooks) }

// identifies reports whether a saved value of this setting means its app is
// connected. An on/off switch, a name or a folder alone doesn't.
func identifies(s Setting) bool {
	if s.Type == "secret" || s.Type == "url" {
		return true
	}
	return strings.HasSuffix(s.Key, "_CLIENT_ID") || s.Key == "STEAM_ID" || s.Key == "OPENLIBRARY_USER" || s.Key == "RETROACHIEVEMENTS_USER" || s.Key == "KODI_USER"
}

// sameName ignores case, spaces and dashes: "radarr-2" is "Radarr 2".
func sameName(a, b string) bool {
	plain := strings.NewReplacer(" ", "", "-", "", "_", "")
	return strings.EqualFold(plain.Replace(a), plain.Replace(b))
}

func hostOf(raw string) string {
	if !ValidHTTPURL(raw) {
		return ""
	}
	u, _ := url.Parse(strings.TrimSpace(raw))
	return strings.ToLower(u.Host)
}

// ConnectedApps lists what is connected now.
func ConnectedApps() []Connected {
	// A webhook address is an app's when it goes to that app's own server. If
	// two apps share an address, it is left as its own entry.
	owner := map[string]string{}
	var apps []Connected
	for _, a := range Apps() {
		c := Connected{App: a}
		on := false
		for _, k := range a.Keys {
			s, ok := Lookup(k)
			if !ok {
				continue
			}
			c.lookup = append(c.lookup, s)
			v, src := Current(s)
			if v == "" || src == "default" {
				continue
			}
			if identifies(s) {
				on = true
				c.Uses = append(c.Uses, s.Label)
			}
			if s.Type == "url" {
				if h := hostOf(v); h != "" {
					if was, taken := owner[h]; taken && was != a.ID {
						owner[h] = ""
					} else {
						owner[h] = a.ID
					}
				}
			}
			// Its own label, unless that only repeats the name.
			if strings.HasSuffix(k, "_NAME") && s.Instance != "" && !sameName(v, a.Name) {
				c.Name += " (" + v + ")"
			}
		}
		if on || a.ID == "crosswatch" { // CrossWatch can be there as a relay alone
			apps = append(apps, c)
		}
	}
	var loose []Connected
	for _, kind := range []struct{ key, one, does string }{
		{"RELAY_URLS", "Plex webhook relay to ", "Gets a copy of each Plex webhook"},
		{"WEBHOOK_URLS", "JSON webhook to ", "Gets each play as JSON"},
	} {
		s, _ := Lookup(kind.key)
		v, _ := Current(s)
		for _, u := range strings.Split(v, ",") {
			if u = strings.TrimSpace(u); u == "" {
				continue
			}
			host := hostOf(u)
			id := owner[host]
			if parsed, err := url.Parse(u); err == nil && strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/webhook/plexwatcher") {
				id = "crosswatch"
			}
			label := kind.one + host
			if host == "" {
				label = kind.one + "an address that isn't valid"
			}
			mine := false
			for i := range apps {
				if id != "" && apps[i].ID == id {
					apps[i].hooks = append(apps[i].hooks, hook{kind.key, u})
					apps[i].Uses = append(apps[i].Uses, label)
					mine = true
				}
			}
			if !mine {
				sum := sha256.Sum256([]byte(kind.key + "|" + u))
				loose = append(loose, Connected{App: App{ID: "hook-" + hex.EncodeToString(sum[:6]), Name: label, Does: kind.does},
					Uses: []string{s.Label}, hooks: []hook{{kind.key, u}}})
			}
		}
	}
	out := apps[:0]
	for _, c := range apps {
		if len(c.Uses) > 0 {
			out = append(out, c)
		}
	}
	return append(out, loose...)
}

// Removal says what to save and what to forget so an app is no longer
// connected. A value that comes from the environment is covered with a blank.
func (c Connected) Removal() (set map[string]string, remove []string) {
	set = map[string]string{}
	blank := func(s Setting) {
		switch {
		case strings.TrimSpace(os.Getenv(s.Key)) == "":
			remove = append(remove, s.Key)
		case s.Type == "bool":
			set[s.Key] = "false"
		default:
			set[s.Key] = ""
		}
	}
	for _, s := range c.lookup {
		blank(s)
	}
	for _, key := range []string{"RELAY_URLS", "WEBHOOK_URLS"} {
		gone := map[string]bool{}
		for _, h := range c.hooks {
			if h.key == key {
				gone[h.url] = true
			}
		}
		if len(gone) == 0 {
			continue
		}
		s, _ := Lookup(key)
		v, _ := Current(s)
		// The place of a removed address stays empty: queued sends go by
		// position, and must not move on to the next address.
		parts := strings.Split(v, ",")
		left := false
		for i, u := range parts {
			parts[i] = strings.TrimSpace(u)
			if gone[parts[i]] {
				parts[i] = ""
			}
			left = left || parts[i] != ""
		}
		if left {
			set[key] = strings.Join(parts, ",")
		} else {
			blank(s)
		}
	}
	return set, remove
}
