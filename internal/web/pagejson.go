package web

import (
	"net/http"
	"reflect"
)

// The apps show the website's pages natively by asking a page for JSON
// (Accept: application/json). The page then sends the data it would have
// drawn, but only the fields listed here: page data also carries settings,
// API keys and webhook addresses that must never leave as JSON.
var pageFields = map[string][]string{
	// Home: the layout and the optional cards on it (by card id), plus the
	// ids still being worked out.
	"dashboard": {"Title", "User", "Users", "NextFor", "Home", "Cards", "CardsPending"},
	"watchlist": {"Title", "Missing", "ListID", "List", "Lists", "Items", "Posters", "Counts", "Filter", "User", "Users", "Pager", "Dropped"},
	"calendar":  {"Title", "View", "Label", "Days", "Shown", "Problem", "NoArr", "MineOnly", "Prev", "Next", "Today", "Month", "Week", "HasFeed"},
	"year":      {"Title", "Y", "User", "Users"},
	"search":    {"Title", "Q", "Groups", "Count"},
	"streaming": {"Title", "Services", "Sources", "Users", "CanResolve", "TraktPull", "SimklPull", "Jobs", "Refresh"},
	"library":   {"Title", "Sum", "Lists", "Items", "IQ", "Next", "HasMore", "LastRun", "LastFull", "HasPlex", "Jobs", "Refresh"},
	"comics":    {"Title", "Comics", "Stats", "Q", "Next", "HasMore", "Jobs", "Refresh"},
	"shelf":     {"Title", "IsGames", "Type", "Stats", "Items", "Recent", "Statuses", "Q", "NextURL", "HasMore", "Jobs", "Refresh"},
	"recs": {"Title", "Users", "User", "Providers", "HasSeerr", "HasFrontarr", "HasClaude", "HasGemini", "HasOpenAI", "OrderLabel", "Jobs", "Refresh", "SourceGroups",
		"SourcesChecked", "SourcesTotal", "Ignored", "IgnoredTotal", "IgnoredFind", "IgnoredShown", "Pickers", "LastRun", "RefreshHours", "Recs", "Total", "Matching",
		"From", "To", "View", "Pages", "MovieTo", "ShowTo", "Problem", "RecMax", "LastCount", "AIIncludeAdult", "MyServices", "NextRun"},
	"show": {"Title", "Missing", "Show", "User", "Users", "DefaultUser", "Dropped", "Ratings", "Info", "Episodes", "Seasons",
		"Season", "IsSeason", "Plays", "Watched", "Total", "Last", "WatchID", "Lists", "Checkin", "MyRating", "RateFor", "RateTo",
		"Jobs", "Refresh", "Plezy"},
	"title": {"Title", "Missing", "Media", "Plays", "Ratings", "Info", "User", "Users", "DefaultUser", "CanMark", "DropShow",
		"Dropped", "WatchID", "WatchKind", "WatchTitle", "WatchYear", "Lists", "Checkin", "MyRating", "RateFor", "RateTo", "Plezy"},
}

// pageJSONWriter marks a page request from an app that wants JSON. blocks:
// the app asked for the page as blocks (X-View: blocks), even one with an app
// view of its own.
type pageJSONWriter struct {
	http.ResponseWriter
	blocks bool
}

func (p pageJSONWriter) Unwrap() http.ResponseWriter { return p.ResponseWriter }

// asPageJSON wraps a GET that asks for JSON, so render answers with data.
func asPageJSON(w http.ResponseWriter, r *http.Request) http.ResponseWriter {
	if r.Method == http.MethodGet && wantsJSON(r) {
		return pageJSONWriter{w, r.Header.Get("X-View") == "blocks"}
	}
	return w
}

// renderPageJSON sends a page's listed fields, or says the page has no app view.
func renderPageJSON(w http.ResponseWriter, page string, data M) {
	keys, ok := pageFields[page]
	w.Header().Set("Cache-Control", "no-store")
	if !ok {
		jsonError(w, http.StatusNotAcceptable, "This page has no app view yet. Open it as a web page.")
		return
	}
	out := M{"page": page}
	if v, ok := data["Hidden"]; ok { // every page: the sections this person hid
		out["Hidden"] = v
	}
	for _, k := range keys {
		v, ok := data[k]
		if !ok || v == nil || reflect.TypeOf(v).Kind() == reflect.Func {
			continue
		}
		out[k] = v
	}
	writeJSON(w, out)
}
