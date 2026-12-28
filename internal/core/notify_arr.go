package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Sonarr, Radarr and Whisparr tell BackTrackarr what they do through the
// webhook they already send here (arr_hooks.go). Each thing they can report
// is a trigger; each instance sends its triggers to a channel of its own,
// and any one trigger can go to a different channel or be switched off. So
// the apps need no Discord connection of their own: they tell BackTrackarr,
// and BackTrackarr tells you.

// ArrTriggerInfo describes one thing an instance can report.
type ArrTriggerInfo struct {
	ID, Label, Help string
	Color           int
}

// ArrTriggers is every trigger, in the order the page lists them.
var ArrTriggers = []ArrTriggerInfo{
	{"grab", "Grabbed", "A release was picked and sent to the download client.", 0x58a6ff},
	{"import", "Imported", "A download finished and its file is in the library.", 0x3fb950},
	{"upgrade", "Upgraded", "A better copy replaced the one that was there.", 0x2ea043},
	{"added", "Title added", "Something new was added to the app.", 0xa371f7},
	{"deleted", "Title deleted", "Something was removed from the app, with or without its files.", 0xf85149},
	{"file_deleted", "File deleted", "One file was deleted, by hand, by auto-delete, or because it went missing.", 0xd29922},
	{"file_replaced", "Old file removed for an upgrade", "The copy an upgrade replaced was deleted.", 0x8b949e},
	{"rename", "Renamed", "Files were renamed.", 0x8b949e},
	{"manual", "Needs you", "A download couldn't be imported on its own and waits for you.", 0xf85149},
	{"health", "Health problem", "The app found something wrong: an indexer, a download client, a folder.", 0xf85149},
	{"health_ok", "Health restored", "A health problem went away.", 0x3fb950},
	{"update", "App updated", "The app installed a new version of itself.", 0x58a6ff},
	{"other", "Anything else", "Any other event the app sends.", 0x8b949e},
}

// ArrNotify is what one instance's events do.
type ArrNotify struct {
	On       bool                      `json:"on"`
	Channel  string                    `json:"channel"`           // where its triggers go, unless one says otherwise
	Mention  string                    `json:"mention,omitempty"` // as NotifyRule.Mention
	Triggers map[string]ArrTriggerRule `json:"triggers,omitempty"`
}

// ArrTriggerRule is one trigger's own choice. The zero value is "on, to the
// instance's channel", so a new trigger is sent without anyone ticking it.
type ArrTriggerRule struct {
	Off     bool   `json:"off,omitempty"`
	Channel string `json:"channel,omitempty"`
}

// arrPayload is the part of a webhook body the notices use. Sonarr, Radarr
// and Whisparr share the shape; each fills in what it has.
type arrPayload struct {
	EventType string `json:"eventType"`
	Series    *struct {
		Title string `json:"title"`
		Year  int    `json:"year"`
	} `json:"series"`
	Movie *struct {
		Title string `json:"title"`
		Year  int    `json:"year"`
	} `json:"movie"`
	Artist *struct {
		Name string `json:"name"`
	} `json:"artist"`
	Albums []struct {
		Title string `json:"title"`
	} `json:"albums"`
	Album *struct {
		Title string `json:"title"`
	} `json:"album"`
	Author *struct {
		Name string `json:"name"`
	} `json:"author"`
	Books []struct {
		Title string `json:"title"`
	} `json:"books"`
	Book *struct {
		Title string `json:"title"`
	} `json:"book"`
	Episodes []struct {
		Season  int    `json:"seasonNumber"`
		Episode int    `json:"episodeNumber"`
		Title   string `json:"title"`
	} `json:"episodes"`
	Release *struct {
		Quality string `json:"quality"`
		Title   string `json:"releaseTitle"`
		Indexer string `json:"indexer"`
		Size    int64  `json:"size"`
	} `json:"release"`
	EpisodeFile     *arrFile  `json:"episodeFile"`
	EpisodeFiles    []arrFile `json:"episodeFiles"` // ImportComplete: every file of the download
	MovieFile       *arrFile  `json:"movieFile"`
	IsUpgrade       bool      `json:"isUpgrade"`
	DownloadClient  string    `json:"downloadClient"`
	DeleteReason    string    `json:"deleteReason"`
	DeletedFiles    *bool     `json:"deletedFiles"`
	Level           string    `json:"level"`
	Message         string    `json:"message"`
	WikiURL         string    `json:"wikiUrl"`
	PreviousVersion string    `json:"previousVersion"`
	NewVersion      string    `json:"newVersion"`
}

type arrFile struct {
	Quality string `json:"quality"`
	Path    string `json:"relativePath"`
	Size    int64  `json:"size"`
}

// arrTrigger names the trigger an event belongs to. "" is nothing to send.
func arrTrigger(p arrPayload) string {
	switch p.EventType {
	case "Test", "":
		return ""
	case "Grab":
		return "grab"
	case "Download", "ImportComplete":
		if p.IsUpgrade {
			return "upgrade"
		}
		return "import"
	case "AlbumDownload", "TrackDownload", "BookDownload", "BookFileImported":
		return "import"
	case "DownloadFailure", "ImportFailure", "DownloadFailed", "ImportFailed":
		return "manual"
	case "ArtistAdd", "ArtistAdded", "AuthorAdd", "AuthorAdded", "AlbumAdd", "BookAdd":
		return "added"
	case "ArtistDelete", "AlbumDelete", "AuthorDelete", "BookDelete":
		return "deleted"
	case "TrackFileDelete", "BookFileDelete":
		return "file_deleted"
	case "Rename", "Retag", "TrackRetag", "BookRetag":
		return "rename"
	case "SeriesAdd", "MovieAdded", "MovieAdd":
		return "added"
	case "SeriesDelete", "MovieDelete":
		return "deleted"
	case "EpisodeFileDelete", "MovieFileDelete":
		if strings.EqualFold(p.DeleteReason, "upgrade") {
			return "file_replaced"
		}
		return "file_deleted"
	case "Health":
		return "health"
	case "HealthRestored":
		return "health_ok"
	case "ApplicationUpdate":
		return "update"
	case "ManualInteractionRequired":
		return "manual"
	}
	return "other"
}

// arrSubject is what the event is about: "Wayne (2019) S01E03".
func arrSubject(p arrPayload) (subject, link string) {
	switch {
	case p.Series != nil && p.Series.Title != "":
		subject = p.Series.Title
		if p.Series.Year > 0 {
			subject += fmt.Sprintf(" (%d)", p.Series.Year)
		}
		switch n := len(p.Episodes); {
		case n == 1:
			subject += fmt.Sprintf(" S%02dE%02d", p.Episodes[0].Season, p.Episodes[0].Episode)
		case n > 1 && n <= 3:
			for i, ep := range p.Episodes {
				if i == 0 {
					subject += fmt.Sprintf(" S%02dE%02d", ep.Season, ep.Episode)
				} else {
					subject += fmt.Sprintf("+E%02d", ep.Episode)
				}
			}
		case n > 3:
			subject += fmt.Sprintf(", %d episodes", n)
		}
		link = "/show?" + url.Values{"t": {p.Series.Title}}.Encode()
	case p.Movie != nil && p.Movie.Title != "":
		subject = p.Movie.Title
		if p.Movie.Year > 0 {
			subject += fmt.Sprintf(" (%d)", p.Movie.Year)
		}
		link = "/find?" + url.Values{"kind": {"movie"}, "q": {p.Movie.Title}}.Encode()
	case p.Artist != nil && p.Artist.Name != "":
		subject = p.Artist.Name
		if p.Album != nil && p.Album.Title != "" {
			subject += ": " + p.Album.Title
		} else if len(p.Albums) == 1 {
			subject += ": " + p.Albums[0].Title
		} else if len(p.Albums) > 1 {
			subject += fmt.Sprintf(", %d albums", len(p.Albums))
		}
	case p.Author != nil && p.Author.Name != "":
		subject = p.Author.Name
		if p.Book != nil && p.Book.Title != "" {
			subject += ": " + p.Book.Title
		} else if len(p.Books) == 1 {
			subject += ": " + p.Books[0].Title
		} else if len(p.Books) > 1 {
			subject += fmt.Sprintf(", %d books", len(p.Books))
		}
	}
	return subject, link
}

// arrAbout is the title an app's message is about.
func arrAbout(p arrPayload) *NoticeAbout {
	switch {
	case p.Series != nil && p.Series.Title != "":
		return &NoticeAbout{Kind: "show", Title: p.Series.Title}
	case p.Movie != nil && p.Movie.Title != "":
		return &NoticeAbout{Kind: "movie", Title: p.Movie.Title, Year: p.Movie.Year}
	case p.Artist != nil && p.Artist.Name != "":
		return &NoticeAbout{Kind: "artist", Title: p.Artist.Name}
	case p.Author != nil && p.Author.Name != "":
		return &NoticeAbout{Kind: "book", Title: p.Author.Name}
	}
	return nil
}

// deleteReasons puts the apps' words for why a file went into plain ones.
var deleteReasons = map[string]string{
	"manual":           "Deleted by hand or by auto-delete",
	"missingfromdisk":  "The file was missing from the disk",
	"upgrade":          "Replaced by an upgrade",
	"nolinkedepisodes": "It no longer matched any episode",
	"manualoverride":   "Replaced by a manual import",
}

// arrNotice turns one webhook body into a notice. ok is false when the event
// is not one to announce (a test, or a body that says nothing).
func arrNotice(instance string, body []byte) (n Notice, trigger string, ok bool) {
	var p arrPayload
	if json.Unmarshal(body, &p) != nil {
		return n, "", false
	}
	trigger = arrTrigger(p)
	if trigger == "" {
		return n, "", false
	}
	subject, link := arrSubject(p)
	n = Notice{Event: "arr", URL: link, About: arrAbout(p)}
	for _, t := range ArrTriggers {
		if t.ID == trigger {
			n.Color = t.Color
		}
	}
	add := func(name, value string) {
		if strings.TrimSpace(value) != "" {
			n.Fields = append(n.Fields, [2]string{name, value})
		}
	}
	add("From", instance)
	file := p.EpisodeFile
	if file == nil {
		file = p.MovieFile
	}
	if file == nil && len(p.EpisodeFiles) == 1 {
		file = &p.EpisodeFiles[0]
	}
	title := func(verb string) string {
		if subject == "" {
			return verb + " in " + instance
		}
		return verb + ": " + subject
	}
	switch trigger {
	case "grab":
		n.Title = title("Grabbed")
		if p.Release != nil {
			add("Quality", p.Release.Quality)
			add("Release", p.Release.Title)
			add("Indexer", p.Release.Indexer)
			if p.Release.Size > 0 {
				add("Size", sizeText(p.Release.Size))
			}
		}
		add("Download client", p.DownloadClient)
	case "import", "upgrade":
		n.Title = title(map[string]string{"import": "Imported", "upgrade": "Upgraded"}[trigger])
		n.repeat = arrRepeatKeys(instance, p)
		if file != nil {
			add("Quality", file.Quality)
			add("File", file.Path)
			if file.Size > 0 {
				add("Size", sizeText(file.Size))
			}
		}
		if len(p.Episodes) == 1 {
			add("Episode", p.Episodes[0].Title)
		}
	case "rename":
		n.Title = title("Renamed")
	case "added":
		n.Title = title("Added")
	case "deleted":
		n.Title = title("Deleted")
		if p.DeletedFiles != nil {
			add("Files", map[bool]string{true: "Deleted too", false: "Left on the disk"}[*p.DeletedFiles])
		}
	case "file_deleted", "file_replaced":
		n.Title = title("File deleted")
		if file != nil {
			add("Quality", file.Quality)
			add("File", file.Path)
		}
		reason := deleteReasons[strings.ToLower(p.DeleteReason)]
		if reason == "" {
			reason = p.DeleteReason
		}
		add("Why", reason)
	case "manual":
		n.Title = title("Needs you")
		n.Description = "A download couldn't be imported on its own. Open " + instance + " and look at its queue."
		add("Download client", p.DownloadClient)
	case "health":
		n.Title = "Health problem in " + instance
		n.critical = strings.EqualFold(p.Level, "error") // the most serious of the app's levels: something stopped working
		n.Description = p.Message
		add("Level", p.Level)
		add("More", p.WikiURL)
		n.Dedupe = instance + "|" + p.Message
	case "health_ok":
		n.Title = "Health restored in " + instance
		n.Description = p.Message
		n.Dedupe = instance + "|" + p.Message
	case "update":
		n.Title = instance + " updated itself"
		add("From version", p.PreviousVersion)
		add("To version", p.NewVersion)
		n.Description = p.Message
	default:
		n.Title = title(p.EventType)
		n.Description = p.Message
	}
	return n, trigger, true
}

// arrRepeatKeys names each episode or movie an import is about. Sonarr
// sends "Download" for each file as it lands and then, when "On Import
// Complete" is ticked, "ImportComplete" for the whole download: the same
// import twice, seconds apart. The second is dropped when everything in it
// was announced in the last few minutes; one with anything new still goes.
func arrRepeatKeys(instance string, p arrPayload) []string {
	var keys []string
	switch {
	case p.Series != nil && p.Series.Title != "":
		for _, ep := range p.Episodes {
			keys = append(keys, fmt.Sprintf("import|%s|%s|%d|S%02dE%02d", instance, p.Series.Title, p.Series.Year, ep.Season, ep.Episode))
		}
	case p.Movie != nil && p.Movie.Title != "":
		keys = append(keys, fmt.Sprintf("import|%s|movie|%s|%d", instance, p.Movie.Title, p.Movie.Year))
	}
	return keys
}

// arrRepeatWindow is how long an import counts as just announced.
const arrRepeatWindow = 5 * time.Minute

// repeated says whether every key was seen within arrRepeatWindow, and
// remembers them all as seen now.
func (e *Engine) repeated(keys []string) bool {
	if len(keys) == 0 {
		return false
	}
	e.notes.init()
	e.notes.mu.Lock()
	defer e.notes.mu.Unlock()
	now, all := time.Now(), true
	for _, k := range keys {
		if t, ok := e.notes.recent[k]; !ok || now.Sub(t) > arrRepeatWindow {
			all = false
		}
	}
	for _, k := range keys {
		e.notes.recent[k] = now
	}
	return all
}

// notifyArr announces one webhook event, if its instance and trigger are on.
func (e *Engine) notifyArr(ctx context.Context, instance string, body []byte) {
	n, trigger, ok := arrNotice(instance, body)
	if !ok {
		return
	}
	n.raw = body
	e.sendFrom(ctx, instance, trigger, n)
}
