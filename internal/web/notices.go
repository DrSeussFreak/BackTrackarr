package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// The notification center: every notice, newest first, each with a page of
// its own where it can be dismissed, its kind paused for a while, posted
// silently or muted. Clicking a notice in Discord or on the phone lands on
// that page.

func (s *Server) routesNotices(admin *routeMux) {
	admin.HandleFunc("GET /notices", s.noticesPage)
	admin.HandleFunc("GET /notices/kinds", s.noticeKindsPage)
	admin.HandleFunc("GET /notices/{id}", s.noticePage)
	admin.HandleFunc("POST /notices/{id}/dismiss", s.noticeDismiss)
	admin.HandleFunc("POST /notices/dismiss-all", s.noticeDismissAll)
	admin.HandleFunc("POST /notices/kind", s.noticeKindSet)
}

// noticeSeenKey is the newest notice each person has seen in the center.
func noticeSeenKey(user string) string { return "notify|seen|" + user }

func (s *Server) noticeSeen(ctx context.Context, user string) int64 {
	v, _ := s.st.GetKV(ctx, noticeSeenKey(user))
	n, _ := strconv.ParseInt(v, 10, 64)
	return n
}

// countsAsNew: a notice that was announced, not one that was skipped.
func countsAsNew(l core.NoticeLog) bool {
	return !l.Dismissed && (l.Status == "sent" || l.Status == "waiting")
}

// unreadNotices is the bell's number.
func (s *Server) unreadNotices(ctx context.Context, p permSet) int {
	seen, n := s.noticeSeen(ctx, p.user), 0
	for _, l := range s.noticesFor(ctx, p) {
		if l.ID <= seen {
			break // newest first
		}
		if countsAsNew(l) {
			n++
		}
	}
	return n
}

// noticeRow is one notice in the center.
type noticeRow struct {
	core.NoticeLog
	Kind core.KindState
	Has  bool // its kind is known, so it can be paused or muted
	New  bool
}

func (s *Server) noticeRowFor(ctx context.Context, l core.NoticeLog, seen int64) noticeRow {
	row := noticeRow{NoticeLog: l, New: l.ID > seen && countsAsNew(l)}
	row.Kind, row.Has = s.eng.KindInfo(ctx, l.Mute)
	return row
}

func (s *Server) noticesPage(w http.ResponseWriter, r *http.Request) {
	ctx, q := s.eng.NoticeLook(r.Context()), r.URL.Query()
	user := permsOf(r).user
	seen := s.noticeSeen(ctx, user)
	// Dismissed notices are kept, and still count in the API and on
	// Notifications, but the center never lists them again: a dismissed
	// notice is one you're done with. Undo is offered right after.
	app := q.Get("app")
	var rows []noticeRow
	apps := map[string]int{}
	var newest int64
	for _, l := range s.noticesFor(ctx, permsOf(r)) {
		newest = max(newest, l.ID)
		from := l.From
		if l.Mute != "" {
			from = s.eng.KindApp(ctx, l.Mute)
		}
		if l.Dismissed {
			continue
		}
		apps[from]++
		if app != "" && from != app {
			continue
		}
		if len(rows) < 200 {
			rows = append(rows, s.noticeRowFor(ctx, l, seen))
		}
	}
	if newest > seen && user != "" {
		_ = s.st.SetKV(ctx, noticeSeenKey(user), strconv.FormatInt(newest, 10))
	}
	var appList []M
	for _, g := range s.eng.NoticeKinds(ctx) {
		if apps[g.App] > 0 {
			appList = append(appList, M{"Name": g.App, "Count": apps[g.App]})
			delete(apps, g.App)
		}
	}
	for name, n := range apps { // senders that aren't set up any more
		appList = append(appList, M{"Name": name, "Count": n})
	}
	data := M{"Title": "Notification center", "Nav": "notices", "Rows": rows, "App": app, "Apps": appList,
		"Newest": newest, "Flash": takeFlash(w, r)}
	if id, _ := strconv.ParseInt(q.Get("undo"), 10, 64); id > 0 {
		if l, ok := s.noticeFor(ctx, permsOf(r), id); ok && l.Dismissed {
			data["Undo"] = l
		}
	}
	if n, _ := strconv.Atoi(q.Get("cleared")); n > 0 {
		if c, err := r.Cookie("undoall"); err == nil {
			data["Cleared"] = n
			data["UndoAll"] = strings.ReplaceAll(c.Value, ".", ",")
		}
	}
	s.render(w, "notices", data)
}

// pauseChoices is what Mute for now offers.
var pauseChoices = []struct{ Value, Label string }{
	{"1h", "1 hour"}, {"8h", "8 hours"}, {"1d", "1 day"}, {"1w", "1 week"}, {"forever", "Until I turn it back on"},
}

func pauseFor(v string) (time.Duration, bool) {
	switch v {
	case "1h":
		return time.Hour, true
	case "8h":
		return 8 * time.Hour, true
	case "1d":
		return 24 * time.Hour, true
	case "1w":
		return 7 * 24 * time.Hour, true
	case "forever":
		return -1, true
	}
	return 0, false
}

func (s *Server) noticePage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	l, ok := s.noticeFor(ctx, permsOf(r), id)
	if !ok { // too old, or about something hidden from them: the same answer
		s.flash(w, r, "/notices", "That notice is too old: only the latest "+strconv.Itoa(400)+" are kept.")
		return
	}
	row := s.noticeRowFor(ctx, l, s.noticeSeen(ctx, permsOf(r).user))
	data := M{"Title": l.Title, "Nav": "notices", "N": row, "Pauses": pauseChoices, "Flash": takeFlash(w, r),
		"OptionsAt": optionsAnchor(l.Mute)}
	s.render(w, "notice", data)
}

// optionsAnchor is where a kind's app is on the Notifications page.
func optionsAnchor(key string) string {
	from, _, _ := strings.Cut(key, "|")
	if from == "" || from == "event" {
		return "/notifications#events"
	}
	return "/notifications#n-" + url.PathEscape(from)
}

func (s *Server) noticeDismiss(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, ok := s.noticeFor(ctx, permsOf(r), id); !ok {
		s.flash(w, r, "/notices", "That notice is gone already.")
		return
	}
	if r.FormValue("undo") == "1" {
		s.eng.DismissNotices(ctx, false, 0, id)
		s.flash(w, r, "/notices/"+strconv.FormatInt(id, 10), "It's back in the notification center.")
		return
	}
	s.eng.DismissNotices(ctx, true, 0, id)
	if wantsJSON(r) {
		writeJSON(w, M{"ok": true, "message": "Dismissed."})
		return
	}
	back(w, r, "/notices?undo="+strconv.FormatInt(id, 10))
}

// noticeDismissAll clears the center up to the newest notice it showed, so
// one that arrives meanwhile isn't swept away unseen. undo brings back what
// was cleared.
func (s *Server) noticeDismissAll(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	upTo, _ := strconv.ParseInt(r.FormValue("upto"), 10, 64)
	if undo := r.FormValue("undo"); undo != "" {
		var ids []int64
		for _, v := range strings.Split(undo, ",") {
			if id, err := strconv.ParseInt(v, 10, 64); err == nil {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			s.flash(w, r, "/notices", "Nothing to bring back.")
			return
		}
		n := len(s.eng.DismissNotices(ctx, false, 0, ids...))
		s.flash(w, r, "/notices", "Brought back "+strconv.Itoa(n)+" notices.")
		return
	}
	var shown []int64 // what the center lists, so the count is what they saw
	for _, l := range s.noticesFor(ctx, permsOf(r)) {
		if l.ID <= upTo && !l.Dismissed {
			shown = append(shown, l.ID)
		}
	}
	var changed []int64
	if len(shown) > 0 {
		changed = s.eng.DismissNotices(ctx, true, 0, shown...)
	}
	if len(changed) == 0 {
		s.flash(w, r, "/notices", "Nothing to clear.")
		return
	}
	ids := make([]string, len(changed))
	for i, id := range changed {
		ids[i] = strconv.FormatInt(id, 10)
	}
	http.SetCookie(w, &http.Cookie{Name: "undoall", Value: strings.Join(ids, "."), Path: "/notices", MaxAge: 600, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	back(w, r, "/notices?cleared="+strconv.Itoa(len(changed)))
}

// noticeKindSet changes one kind: on, silent, paused for a while, or muted.
func (s *Server) noticeKindSet(w http.ResponseWriter, r *http.Request) {
	to := r.FormValue("back")
	if !strings.HasPrefix(to, "/notices") {
		to = "/notices/kinds"
	}
	msg, err := s.setKind(r.Context(), r.FormValue("kind"), r.FormValue("do"))
	if err != nil && !errors.Is(err, errKindChoice) {
		s.fail(w, err)
		return
	}
	s.flash(w, r, to, msg)
}

// errKindChoice: the kind or what to do with it isn't known; the message
// says which.
var errKindChoice = errors.New("not a choice")

// setKind turns one kind on, posts it silently, pauses it or mutes it, and
// says so in words.
func (s *Server) setKind(ctx context.Context, key, do string) (string, error) {
	k, ok := s.eng.KindInfo(ctx, key)
	if !ok {
		return "That kind of notice isn't known any more.", errKindChoice
	}
	name := "\u201c" + k.Label + "\u201d from " + k.App
	// One kind is "it"; a pair (see core.KindPartner) is "they".
	is, it, isnt, arrives := " is", "it", "It isn't", "it still arrives"
	comes := "It comes back on by itself; until then it is"
	if k.PartnerLabel != "" {
		name, is, it = "\u201c"+k.Label+"\u201d and \u201c"+k.PartnerLabel+"\u201d from "+k.App, " are", "them"
		isnt, arrives = "They aren't", "they still arrive"
		comes = "They come back on by themselves; until then they are"
	}
	var err error
	msg := ""
	switch do {
	case "on": // everything off: not muted, not paused, with a ping
		if err = s.eng.SetMuted(ctx, key, false); err == nil {
			if err = s.eng.PauseKind(ctx, key, 0); err == nil {
				err = s.eng.SetSilent(ctx, key, false)
			}
		}
		msg = name + is + " on."
		if k.AppOff {
			msg += " " + k.App + " is switched off for Discord on Notifications, so it doesn't go there."
		}
	case "silent":
		if err = s.eng.SetMuted(ctx, key, false); err == nil {
			if err = s.eng.PauseKind(ctx, key, 0); err == nil {
				err = s.eng.SetSilent(ctx, key, true)
			}
		}
		msg = name + is + " silent: " + arrives + ", without a sound."
	case "mute":
		err = s.eng.SetMuted(ctx, key, true)
		msg = "Muted " + name + ". " + isnt + " sent or shown anywhere until you turn " + it + " back on, unless something is critical."
	default:
		d, ok := pauseFor(strings.TrimPrefix(do, "pause:"))
		if !ok {
			return "Pick what to do with it first.", errKindChoice
		}
		if err = s.eng.SetMuted(ctx, key, false); err == nil {
			err = s.eng.PauseKind(ctx, key, d)
		}
		k, _ = s.eng.KindInfo(ctx, key)
		if k.Until > 0 {
			msg = "Paused " + name + " until " + time.Unix(k.Until, 0).Local().Format("Mon Jan 2, 3:04 pm") + ". " + comes + " listed here as paused."
		} else {
			msg = "Paused " + name + " until you turn " + it + " back on. Still listed here as paused."
		}
	}
	return msg, err
}

// noticeKindsPage is every app's kinds of notice, changeable in one place.
func (s *Server) noticeKindsPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s.render(w, "noticekinds", M{"Title": "Notices by app", "Nav": "notices", "Apps": s.eng.NoticeKinds(ctx), "Pauses": pauseChoices,
		"Flash": takeFlash(w, r)})
}
