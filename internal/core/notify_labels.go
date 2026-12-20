package core

// Each app's own words for the triggers. Lidarr has artists and albums, not
// shows or movies; Prowlarr only searches, so it never imports or renames.
// The IDs stay the same everywhere, so what someone ticked carries over.

type triggerWords struct{ label, about string }

var appTriggerWords = map[string]map[string]triggerWords{
	"sonarr": {
		"added":         {"Show added", "A show was added to Sonarr."},
		"deleted":       {"Show deleted", "A show was removed from Sonarr, with or without its files."},
		"file_deleted":  {"Episode file deleted", "One episode's file was deleted, by hand, by auto-delete, or because it went missing."},
		"file_replaced": {"Old episode file removed for an upgrade", "The episode file an upgrade replaced was deleted."},
	},
	"radarr": {
		"added":         {"Movie added", "A movie was added to Radarr."},
		"deleted":       {"Movie deleted", "A movie was removed from Radarr, with or without its file."},
		"file_deleted":  {"Movie file deleted", "A movie's file was deleted, by hand, by auto-delete, or because it went missing."},
		"file_replaced": {"Old movie file removed for an upgrade", "The movie file an upgrade replaced was deleted."},
	},
	"whisparr": {
		"added":   {"Title added", "A title was added to Whisparr."},
		"deleted": {"Title deleted", "A title was removed from Whisparr, with or without its files."},
	},
	"lidarr": {
		"grab":         {"Album grabbed", "An album release was picked and sent to the download client."},
		"import":       {"Album imported", "A download finished and its tracks are in the music library."},
		"upgrade":      {"Album upgraded", "A better copy of an album replaced the one that was there."},
		"added":        {"Artist or album added", "An artist or an album was added to Lidarr."},
		"deleted":      {"Artist or album deleted", "An artist or an album was removed from Lidarr."},
		"file_deleted": {"Track file deleted", "A track's file was deleted."},
		"rename":       {"Renamed or retagged", "Track files were renamed or their tags rewritten."},
	},
	"readarr": {
		"grab":         {"Book grabbed", "A book release was picked and sent to the download client."},
		"import":       {"Book imported", "A download finished and the book is in the library."},
		"upgrade":      {"Book upgraded", "A better copy of a book replaced the one that was there."},
		"added":        {"Author or book added", "An author or a book was added to Readarr."},
		"deleted":      {"Author or book deleted", "An author or a book was removed from Readarr."},
		"file_deleted": {"Book file deleted", "A book's file was deleted."},
		"rename":       {"Renamed or retagged", "Book files were renamed or their tags rewritten."},
	},
	"prowlarr": {
		"grab": {"Release grabbed", "A release found through Prowlarr was sent to a download client."},
	},
}

// What each app never sends, so it isn't offered.
var appSkipsTriggers = map[string]map[string]bool{
	"lidarr":   {"file_replaced": true},
	"readarr":  {"file_replaced": true},
	"prowlarr": {"import": true, "upgrade": true, "added": true, "deleted": true, "file_deleted": true, "file_replaced": true, "rename": true, "manual": true},
}

// TriggersFor is ArrTriggers in one app's own words: "sonarr", "radarr",
// "whisparr", "lidarr", "readarr" or "prowlarr". Anything else gets the
// general words.
func TriggersFor(kind string) []ArrTriggerInfo {
	words, skip := appTriggerWords[kind], appSkipsTriggers[kind]
	out := make([]ArrTriggerInfo, 0, len(ArrTriggers))
	for _, t := range ArrTriggers {
		if skip[t.ID] {
			continue
		}
		if w, ok := words[t.ID]; ok {
			t.Label, t.Help = w.label, w.about
		}
		out = append(out, t)
	}
	return out
}
