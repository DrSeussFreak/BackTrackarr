// Package config loads all settings from environment variables.
package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Listen        string
	DataDir       string
	BaseURL       string
	PrivateURL    string // how apps on the network reach this app; blank = BaseURL
	AppConfigDir  string // other apps' config folders, mounted read-only, to read their keys
	AdminUser     string
	AdminPassword string
	WebhookToken  string
	LogLevel      slog.Level
	TimeZone      string // from TZ or the Settings page

	// A play counts as "watched" once progress reaches this percentage.
	WatchedPercent float64
	// The same point for other media. Zero means the default of 90.
	MusicPercent, BookPercent, AudiobookPercent, ComicPercent float64

	PlexURL   string
	PlexToken string
	// If > 0, poll Plex /status/sessions instead of (or in addition to) webhooks.
	// Use this when you don't have Plex Pass.
	PlexPoll time.Duration

	// Plex usernames whose plays are sent to external services.
	// Empty = only the server owner.
	ScrobbleUsers []string

	TraktClientID     string
	TraktClientSecret string
	SimklClientID     string
	FloppyURL         string
	FloppyToken       string
	RelayURLs         []string
	WebhookURLs       []string

	BackupKeep     int
	BackupCompress bool
	BackupEvery    string // one of BackupEveryOptions

	// Read only from the environment: it's needed before the database opens.
	EncryptionKeyFile string
	DriveClientID     string
	DriveClientSecret string
	DriveFolder       string
	DriveKeep         int

	// Plex archive and tools. BackTrackarr only reads from Plex unless PlexAllowWrites.
	PlexAllowWrites  bool
	PlexArchiveEvery time.Duration // incremental archive of metadata, playlists, collections
	PlexWatchScan    time.Duration // detects "mark as watched" presses
	PlexAllUsers     bool          // also archive and scan shared/managed users
	PlezyButtons     bool          // show "Play in Plezy" buttons on title pages
	PlexWatchlist    bool          // add watchlist titles to the owner's Plex watchlist (add-only; also needs PlexAllowWrites)
	PlexTVURL        string

	// Libraries (by name) whose plays are stored but never sent anywhere,
	// e.g. adult libraries. Also left out of AI recommendations by default.
	PrivateLibraries []string

	ClzImportDir string

	Arr             []ArrInstance
	MediaServers    []MediaServer // Jellyfin / Emby targets for playlist copies
	ArrArchiveEvery time.Duration

	AnthropicKey   string
	AnthropicModel string
	AnthropicURL   string
	GeminiKey      string
	GeminiModel    string
	GeminiURL      string
	OpenAIKey      string
	OpenAIModel    string
	OpenAIURL      string
	AIOrder        []string // which AI service is asked first, second and last
	AIIncludeAdult bool
	RecRefresh     time.Duration // how often recommendations refresh on their own (0 = off)

	// Streaming services (Netflix, Disney+, Hulu, Prime Video...): no public
	// APIs exist, so plays come from history exports, the browser userscript,
	// or Trakt/Simkl pulls. TMDB (or Trakt) turns titles into ids.
	TMDBKey      string
	TMDBURL      string
	TMDBImageURL string // posters
	// Covers and details for comics and books. Both are optional.
	ComicVineKey   string
	ComicVineURL   string
	GoogleBooksKey string
	GoogleBooksURL string
	// OMDb adds IMDb and Rotten Tomatoes ratings to recommendations (optional).
	OMDBKey         string
	OMDBURL         string
	StreamingRegion string   // for where-to-watch, e.g. US, GB, CA
	MyServices      []string // your subscriptions, highlighted on recommendations
	TrackerPull     time.Duration
	TrackerPullUser string
	StreamImportDir string
	EnvFile         string // settings file that was loaded, if any

	Shelf ShelfConfig // books, audiobooks and games

	SeerrURL    string // Jellyseerr or Overseerr
	FrontarrURL string // Frontarr, for "Play in Frontarr"
	FrontarrKey string // the key Frontarr gave when pairing; it only reads
	SeerrKey    string

	// More *arr apps. Read-only: the Calendar, Health and Connections pages
	// read them, and Frontarr uses them through BackTrackarr.
	More MoreArrs

	// Other trackers whose history can be imported. All read-only.
	TautulliURL     string
	TautulliKey     string
	CrossWatchURL   string
	CrossWatchToken string
	PlektURL        string
	PlektKey        string

	// More connections, each off until its switch is on.
	MDBListEnabled      bool
	MDBListKey          string
	MDBListURL          string
	KodiEnabled         bool
	KodiURL             string
	KodiUser            string
	KodiPassword        string
	ListenBrainzEnabled bool
	ListenBrainzToken   string
	ListenBrainzURL     string
	AniListEnabled      bool
	AniListToken        string
	AniListURL          string
	MALEnabled          bool
	MALClientID         string
	MALClientSecret     string
	MALURL              string
	MALAuthURL          string

	// Sign-in. AuthReset removes MFA and passkeys at startup (lost authenticator).
	SessionTTL time.Duration
	TrustProxy bool
	AuthReset  bool
}

// ShelfConfig holds the book, audiobook and game sources. BackTrackarr only
// reads from them. Each covers one account.
type ShelfConfig struct {
	SyncEvery      time.Duration
	User           string // local user for reads and plays; default: the Plex owner
	BooksImportDir string
	GamesImportDir string

	AudiobookshelfURL   string
	AudiobookshelfToken string
	KomgaURL            string
	KomgaKey            string
	KavitaURL           string
	KavitaKey           string
	HardcoverURL        string
	HardcoverToken      string
	OpenLibraryURL      string
	OpenLibraryUser     string
	SteamURL            string
	SteamKey            string
	SteamID             string
	RetroURL            string
	RetroUser           string
	RetroKey            string
	RommURL             string
	RommToken           string
}

func loadShelf(dataDir string) ShelfConfig {
	addr := func(k, def string) string { return strings.TrimRight(env(k, def), "/") }
	return ShelfConfig{
		SyncEvery:           time.Duration(envInt("SHELF_SYNC_MINUTES", 180)) * time.Minute,
		User:                env("SHELF_USER", ""),
		BooksImportDir:      env("BOOKS_IMPORT_DIR", dataDir+"/import/books"),
		GamesImportDir:      env("GAMES_IMPORT_DIR", dataDir+"/import/games"),
		AudiobookshelfURL:   addr("AUDIOBOOKSHELF_URL", ""),
		AudiobookshelfToken: env("AUDIOBOOKSHELF_TOKEN", ""),
		KomgaURL:            addr("KOMGA_URL", ""),
		KomgaKey:            env("KOMGA_API_KEY", ""),
		KavitaURL:           addr("KAVITA_URL", ""),
		KavitaKey:           env("KAVITA_API_KEY", ""),
		HardcoverURL:        addr("HARDCOVER_BASE_URL", "https://api.hardcover.app"),
		HardcoverToken:      strings.TrimSpace(strings.TrimPrefix(env("HARDCOVER_TOKEN", ""), "Bearer ")),
		OpenLibraryURL:      addr("OPENLIBRARY_BASE_URL", "https://openlibrary.org"),
		OpenLibraryUser:     env("OPENLIBRARY_USER", ""),
		SteamURL:            addr("STEAM_BASE_URL", "https://api.steampowered.com"),
		SteamKey:            env("STEAM_API_KEY", ""),
		SteamID:             env("STEAM_ID", ""),
		RetroURL:            addr("RETROACHIEVEMENTS_BASE_URL", "https://retroachievements.org"),
		RetroUser:           env("RETROACHIEVEMENTS_USER", ""),
		RetroKey:            env("RETROACHIEVEMENTS_API_KEY", ""),
		RommURL:             addr("ROMM_URL", ""),
		RommToken:           env("ROMM_TOKEN", ""),
	}
}

// MediaServer is a Jellyfin or Emby server that playlists can be copied to.
type MediaServer struct {
	Kind   string // jellyfin | emby
	Name   string
	URL    string
	APIKey string
}

// ArrInstance is one Sonarr, Radarr or Whisparr server.
type ArrInstance struct {
	Kind           string // sonarr | radarr | whisparr
	Name           string // unique, e.g. "sonarr", "radarr-4k"
	URL            string
	LinkURL        string // the address a browser opens it at; default URL
	APIKey         string
	Adult          bool
	RootFolder     string // for adding titles; default: the first root folder
	QualityProfile string // name or id; default: the first profile
}

func Load() *Config {
	envFile := loadEnvFile()
	c := &Config{
		Listen:            env("LISTEN", ":8787"),
		DataDir:           env("DATA_DIR", "./data"),
		BaseURL:           strings.TrimRight(env("BASE_URL", ""), "/"),
		PrivateURL:        strings.TrimRight(env("PRIVATE_URL", ""), "/"),
		AppConfigDir:      env("APP_CONFIG_DIR", "/configs"),
		AdminUser:         env("ADMIN_USER", "admin"),
		AdminPassword:     env("ADMIN_PASSWORD", ""),
		WebhookToken:      env("WEBHOOK_TOKEN", ""),
		WatchedPercent:    envFloat("WATCHED_PERCENT", 90),
		MusicPercent:      envFloat("MUSIC_FINISHED_PERCENT", 90),
		BookPercent:       envFloat("BOOK_FINISHED_PERCENT", 90),
		AudiobookPercent:  envFloat("AUDIOBOOK_FINISHED_PERCENT", 90),
		ComicPercent:      envFloat("COMIC_FINISHED_PERCENT", 90),
		PlexURL:           strings.TrimRight(env("PLEX_URL", ""), "/"),
		PlexToken:         env("PLEX_TOKEN", ""),
		PlexPoll:          time.Duration(envInt("PLEX_POLL_SECONDS", 0)) * time.Second,
		ScrobbleUsers:     list("SCROBBLE_USERS"),
		TraktClientID:     env("TRAKT_CLIENT_ID", ""),
		TraktClientSecret: env("TRAKT_CLIENT_SECRET", ""),
		SimklClientID:     env("SIMKL_CLIENT_ID", ""),
		FloppyURL:         strings.TrimRight(env("FLOPPY_URL", ""), "/"),
		FloppyToken:       env("FLOPPY_TOKEN", ""),
		RelayURLs:         slots("RELAY_URLS"),
		WebhookURLs:       slots("WEBHOOK_URLS"),
		BackupKeep:        envInt("BACKUP_KEEP", 7),
		BackupEvery:       env("BACKUP_EVERY", DefaultBackupEvery),
		BackupCompress:    envBool("BACKUP_COMPRESS", true),
		EncryptionKeyFile: strings.TrimSpace(os.Getenv("ENCRYPTION_KEY_FILE")),
		DriveClientID:     env("GDRIVE_CLIENT_ID", ""),
		DriveClientSecret: env("GDRIVE_CLIENT_SECRET", ""),
		DriveFolder:       env("GDRIVE_FOLDER", DefaultDriveFolder),
		DriveKeep:         envInt("GDRIVE_KEEP", 7),
		PlexAllowWrites:   envBool("PLEX_ALLOW_WRITES", false),
		PlexArchiveEvery:  time.Duration(envInt("PLEX_ARCHIVE_MINUTES", 60)) * time.Minute,
		PlexWatchScan:     time.Duration(envInt("PLEX_WATCH_SCAN_SECONDS", 300)) * time.Second,
		PlexAllUsers:      envBool("PLEX_ALL_USERS", true),
		PlezyButtons:      envBool("PLEZY_BUTTONS", false),
		PlexWatchlist:     envBool("PLEX_WATCHLIST_PUSH", false),
		PlexTVURL:         strings.TrimRight(env("PLEXTV_URL", "https://plex.tv"), "/"),
		PrivateLibraries:  list("PRIVATE_LIBRARIES"),
		ArrArchiveEvery:   time.Duration(envInt("ARR_ARCHIVE_HOURS", 12)) * time.Hour,
		AnthropicKey:      env("ANTHROPIC_API_KEY", ""),
		AnthropicModel:    env("CLAUDE_MODEL", "auto"),
		AnthropicURL:      strings.TrimRight(env("ANTHROPIC_BASE_URL", "https://api.anthropic.com"), "/"),
		GeminiKey:         env("GEMINI_API_KEY", ""),
		GeminiModel:       env("GEMINI_MODEL", "auto"),
		GeminiURL:         strings.TrimRight(env("GEMINI_BASE_URL", "https://generativelanguage.googleapis.com"), "/"),
		OpenAIKey:         env("OPENAI_API_KEY", ""),
		OpenAIModel:       env("OPENAI_MODEL", "auto"),
		OpenAIURL:         strings.TrimRight(env("OPENAI_BASE_URL", "https://api.openai.com"), "/"),
		AIOrder:           AIOrder(env("AI_ORDER", DefaultAIOrder)),
		AIIncludeAdult:    envBool("AI_INCLUDE_ADULT", false),
		RecRefresh:        time.Duration(envInt("REC_REFRESH_HOURS", 24)) * time.Hour,
		TMDBKey:           env("TMDB_API_KEY", ""),
		TMDBURL:           strings.TrimRight(env("TMDB_BASE_URL", "https://api.themoviedb.org"), "/"),
		TMDBImageURL:      strings.TrimRight(env("TMDB_IMAGE_BASE_URL", "https://image.tmdb.org"), "/"),
		ComicVineKey:      strings.TrimSpace(env("COMICVINE_API_KEY", "")),
		ComicVineURL:      strings.TrimRight(env("COMICVINE_BASE_URL", "https://comicvine.gamespot.com/api"), "/"),
		GoogleBooksKey:    strings.TrimSpace(env("GOOGLE_BOOKS_API_KEY", "")),
		GoogleBooksURL:    strings.TrimRight(env("GOOGLE_BOOKS_BASE_URL", "https://www.googleapis.com/books/v1"), "/"),
		OMDBKey:           env("OMDB_API_KEY", ""),
		OMDBURL:           strings.TrimRight(env("OMDB_BASE_URL", "https://www.omdbapi.com"), "/"),
		StreamingRegion:   strings.ToUpper(env("STREAMING_REGION", "US")),
		MyServices:        list("MY_STREAMING_SERVICES"),
		TrackerPull:       time.Duration(envInt("TRACKER_PULL_MINUTES", 60)) * time.Minute,
		TrackerPullUser:   env("TRACKER_PULL_USER", ""),
		EnvFile:           envFile,
		TimeZone:          env("TZ", ""),
		SeerrURL:          strings.TrimRight(env("SEERR_URL", ""), "/"),
		FrontarrURL:       strings.TrimRight(env("FRONTARR_URL", ""), "/"),
		FrontarrKey:       env("FRONTARR_API_KEY", ""),
		SeerrKey:          env("SEERR_API_KEY", ""),
		More: MoreArrs{
			LidarrURL: strings.TrimRight(env("LIDARR_URL", ""), "/"), LidarrKey: env("LIDARR_API_KEY", ""),
			ReadarrURL: strings.TrimRight(env("READARR_URL", ""), "/"), ReadarrKey: env("READARR_API_KEY", ""),
			ProwlarrURL: strings.TrimRight(env("PROWLARR_URL", ""), "/"), ProwlarrKey: env("PROWLARR_API_KEY", ""),
			BazarrURL: strings.TrimRight(env("BAZARR_URL", ""), "/"), BazarrKey: env("BAZARR_API_KEY", ""),
			MylarURL: strings.TrimRight(env("MYLAR_URL", ""), "/"), MylarKey: env("MYLAR_API_KEY", ""),
			SabnzbdURL: strings.TrimRight(env("SABNZBD_URL", ""), "/"), SabnzbdKey: env("SABNZBD_API_KEY", ""),
		},
		TautulliURL:     strings.TrimRight(env("TAUTULLI_URL", ""), "/"),
		TautulliKey:     env("TAUTULLI_API_KEY", ""),
		CrossWatchURL:   strings.TrimRight(env("CROSSWATCH_URL", ""), "/"),
		CrossWatchToken: env("CROSSWATCH_TOKEN", ""),
		PlektURL:        strings.TrimRight(env("PLEKT_URL", ""), "/"),
		PlektKey:        env("PLEKT_API_KEY", ""),

		MDBListEnabled:      envBool("MDBLIST_ENABLED", false),
		MDBListKey:          env("MDBLIST_API_KEY", ""),
		MDBListURL:          strings.TrimRight(env("MDBLIST_BASE_URL", "https://api.mdblist.com"), "/"),
		KodiEnabled:         envBool("KODI_ENABLED", false),
		KodiURL:             strings.TrimRight(env("KODI_URL", ""), "/"),
		KodiUser:            env("KODI_USER", ""),
		KodiPassword:        env("KODI_PASSWORD", ""),
		ListenBrainzEnabled: envBool("LISTENBRAINZ_ENABLED", false),
		ListenBrainzToken:   env("LISTENBRAINZ_TOKEN", ""),
		ListenBrainzURL:     strings.TrimRight(env("LISTENBRAINZ_BASE_URL", "https://api.listenbrainz.org"), "/"),
		AniListEnabled:      envBool("ANILIST_ENABLED", false),
		AniListToken:        strings.TrimSpace(strings.TrimPrefix(env("ANILIST_TOKEN", ""), "Bearer ")),
		AniListURL:          strings.TrimRight(env("ANILIST_BASE_URL", "https://graphql.anilist.co"), "/"),
		MALEnabled:          envBool("MAL_ENABLED", false),
		MALClientID:         env("MAL_CLIENT_ID", ""),
		MALClientSecret:     env("MAL_CLIENT_SECRET", ""),
		MALURL:              strings.TrimRight(env("MAL_BASE_URL", "https://api.myanimelist.net"), "/"),
		MALAuthURL:          strings.TrimRight(env("MAL_AUTH_BASE_URL", "https://myanimelist.net"), "/"),
		SessionTTL:          time.Duration(envInt("SESSION_DAYS", 30)) * 24 * time.Hour,
		TrustProxy:          envBool("TRUST_PROXY", false),
		AuthReset:           envBool("AUTH_RESET", false),
	}
	c.ClzImportDir = env("CLZ_IMPORT_DIR", c.DataDir+"/import/clz")
	c.StreamImportDir = env("STREAMING_IMPORT_DIR", c.DataDir+"/import/streaming")
	c.Shelf = loadShelf(c.DataDir)
	c.Arr = loadArr()
	c.MediaServers = loadMediaServers()
	switch strings.ToLower(env("LOG_LEVEL", "info")) {
	case "debug":
		c.LogLevel = slog.LevelDebug
	case "warn":
		c.LogLevel = slog.LevelWarn
	case "error":
		c.LogLevel = slog.LevelError
	default:
		c.LogLevel = slog.LevelInfo
	}
	if c.PlexPoll > 0 && c.PlexPoll < 5*time.Second {
		c.PlexPoll = 5 * time.Second
	}
	return c
}

// loadEnvFile reads KEY=VALUE lines from ENV_FILE, or from backtrackarr.env in
// the working directory or next to the program. Variables already set in the
// environment win. This is how the Windows and Linux installs are configured.
func loadEnvFile() string {
	cands := []string{os.Getenv("ENV_FILE"), "backtrackarr.env"}
	if exe, err := os.Executable(); err == nil {
		cands = append(cands, filepath.Join(filepath.Dir(exe), "backtrackarr.env"))
	}
	for _, p := range cands {
		if p == "" {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			k, v, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(strings.TrimPrefix(k, "export "))
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if _, set := os.LookupEnv(k); !set {
				os.Setenv(k, v)
			}
		}
		return p
	}
	return ""
}

func envBool(k string, def bool) bool {
	switch strings.ToLower(env(k, "")) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}

// loadMediaServers reads JELLYFIN_URL / JELLYFIN_API_KEY (and JELLYFIN_2_..9)
// and the same for EMBY. Optional: _NAME.
func loadMediaServers() []MediaServer {
	var out []MediaServer
	for _, kind := range []string{"jellyfin", "emby"} {
		for n := 1; n <= 9; n++ {
			p := strings.ToUpper(kind) + "_"
			name := kind
			if n > 1 {
				p += strconv.Itoa(n) + "_"
				name += "-" + strconv.Itoa(n)
			}
			if u := strings.TrimRight(env(p+"URL", ""), "/"); u != "" {
				out = append(out, MediaServer{Kind: kind, Name: strings.ToLower(env(p+"NAME", name)), URL: u, APIKey: env(p+"API_KEY", "")})
			}
		}
	}
	return out
}

// Value is a setting as it stands now, saved on the Settings page or from the
// environment, without waiting for a restart.
func Value(k string) string { return env(k, "") }

// ArrNow lists the Sonarr, Radarr and Whisparr servers as the settings stand
// now, without waiting for a restart.
func ArrNow() []ArrInstance { return loadArr() }

// loadArr reads SONARR_URL / SONARR_API_KEY (and SONARR_2_URL ... SONARR_9_URL),
// the same for RADARR and WHISPARR. Optional per instance: _NAME, _ADULT,
// _ROOT_FOLDER, _QUALITY_PROFILE, _LINK_URL. Whisparr instances are always adult.
func loadArr() []ArrInstance {
	var out []ArrInstance
	for _, kind := range []string{"sonarr", "radarr", "whisparr"} {
		for n := 1; n <= 9; n++ {
			p := strings.ToUpper(kind) + "_"
			if n > 1 {
				p += strconv.Itoa(n) + "_"
			}
			u := strings.TrimRight(env(p+"URL", ""), "/")
			if u == "" {
				continue
			}
			name := kind
			if n > 1 {
				name += "-" + strconv.Itoa(n)
			}
			out = append(out, ArrInstance{Kind: kind, Name: strings.ToLower(env(p+"NAME", name)), URL: u,
				LinkURL: strings.TrimRight(env(p+"LINK_URL", u), "/"),
				APIKey:  env(p+"API_KEY", ""), Adult: kind == "whisparr" || envBool(p+"ADULT", false),
				RootFolder: env(p+"ROOT_FOLDER", ""), QualityProfile: env(p+"QUALITY_PROFILE", "")})
		}
	}
	return out
}

func env(k, def string) string {
	if v, ok := override(k); ok { // saved on the Settings page; empty = default
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
		return def
	}
	if v, ok := os.LookupEnv(k); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(env(k, "")); err == nil {
		return n
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if n, err := strconv.ParseFloat(env(k, ""), 64); err == nil {
		return n
	}
	return def
}

func list(k string) []string {
	var out []string
	for _, p := range strings.Split(env(k, ""), ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// slots is list with empty places kept, so each address keeps its position.
func slots(k string) []string {
	out := strings.Split(env(k, ""), ",")
	for i := range out {
		out[i] = strings.TrimSpace(out[i])
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out
}

// FinishPercent is how far through something must be to count as finished.
// kind is movie, episode, track, book, audiobook or comic.
func (c *Config) FinishPercent(kind string) float64 {
	v := c.WatchedPercent
	switch kind {
	case "track":
		v = c.MusicPercent
	case "book":
		v = c.BookPercent
	case "audiobook":
		v = c.AudiobookPercent
	case "comic":
		v = c.ComicPercent
	}
	if v <= 0 || v > 100 {
		return 90
	}
	return v
}

// DefaultDriveFolder is where Drive backups go: a path from My Drive, with
// "/" between folders. "App Backups" is shared with the owner's other apps.
const DefaultDriveFolder = "App Backups/BackTrackarr"

// DefaultBackupEvery is how often backups run unless changed.
const DefaultBackupEvery = "1 day"

// BackupEveryOptions are the choices in Settings, shortest first.
var BackupEveryOptions = []string{"1 hour", "6 hours", "12 hours", "1 day", "2 days", "3 days", "1 week", "2 weeks", "30 days"}

var backupEveryTimes = map[string]time.Duration{
	"1 hour": time.Hour, "6 hours": 6 * time.Hour, "12 hours": 12 * time.Hour,
	"1 day": 24 * time.Hour, "2 days": 48 * time.Hour, "3 days": 72 * time.Hour,
	"1 week": 7 * 24 * time.Hour, "2 weeks": 14 * 24 * time.Hour, "30 days": 30 * 24 * time.Hour,
}

// BackupInterval is the time between backups. An unknown value means 1 day.
func (c *Config) BackupInterval() time.Duration {
	if d, ok := backupEveryTimes[c.BackupEvery]; ok {
		return d
	}
	return 24 * time.Hour
}

// MoreArrs are the *arr apps besides Sonarr, Radarr and Whisparr.
type MoreArrs struct {
	LidarrURL, LidarrKey     string // music: album releases on the Calendar
	ReadarrURL, ReadarrKey   string // books: book releases on the Calendar
	ProwlarrURL, ProwlarrKey string // indexers: problems on Health
	BazarrURL, BazarrKey     string // subtitles: what's missing, on Health
	MylarURL, MylarKey       string // comics: new issues on the Calendar
	SabnzbdURL, SabnzbdKey   string // downloads: its notices on Notifications
}

// DefaultAIOrder: Google first, then OpenAI, and Claude last.
const DefaultAIOrder = "gemini,openai,claude"

// ChoiceLabel is how a dropdown choice reads on the Settings page. An AI
// order "gemini,openai,claude" reads "Gemini, then OpenAI, then Claude".
func ChoiceLabel(key, v string) string {
	if key != "AI_ORDER" {
		return v
	}
	names := map[string]string{"gemini": "Gemini", "openai": "OpenAI", "claude": "Claude"}
	var out []string
	for _, p := range AIOrder(v) {
		out = append(out, names[p])
	}
	return strings.Join(out, ", then ")
}

// AIOrderOptions are the orders the Settings page offers.
var AIOrderOptions = []string{"gemini,openai,claude", "gemini,claude,openai", "openai,gemini,claude", "openai,claude,gemini", "claude,gemini,openai", "claude,openai,gemini"}

// AIOrder reads an order such as "gemini,openai,claude". Anything left out
// or misspelled goes after, in the default order, so every service has a place.
func AIOrder(v string) []string {
	var out []string
	for _, p := range append(strings.Split(strings.ToLower(v), ","), strings.Split(DefaultAIOrder, ",")...) {
		p = strings.TrimSpace(p)
		if (p == "gemini" || p == "openai" || p == "claude") && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}
