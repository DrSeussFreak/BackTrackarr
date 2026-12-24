package web

import (
	"net/http"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Reports, as JSON for the apps (Frontarr draws them): plays and hours by
// person, library, title, device and time, the most and never watched, what
// was added, how streams were sent, and storage.
//
// A person without "See everyone's history" gets their own plays whatever
// ?user= says (the gate rewrites it), and nobody gets anything from a Plex
// library hidden from them.

func (s *Server) routesReports(admin *routeMux) {
	admin.HandleFunc("GET /api/reports", s.apiReports)
}

const reportDay = "2006-01-02"

// reportDates reads ?from= and ?to= (days, both included); the last 30 days
// when missing or wrong. The longest report is 20 years.
func reportDates(r *http.Request, now time.Time) (from, to time.Time) {
	to, err := time.ParseInLocation(reportDay, r.URL.Query().Get("to"), time.Local)
	if err != nil {
		to = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	}
	from, err = time.ParseInLocation(reportDay, r.URL.Query().Get("from"), time.Local)
	if err != nil || from.After(to) {
		from = to.AddDate(0, 0, -29)
	}
	if lo := to.AddDate(-20, 0, 0); from.Before(lo) {
		from = lo
	}
	return from, to
}

func (s *Server) apiReports(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tm := newSteps()
	p := permsOf(r)
	from, to := reportDates(r, time.Now())
	user := r.URL.Query().Get("user")
	hidden := p.hiddenLibList()
	q := store.ReportQuery{User: user, From: from.Unix(), To: to.AddDate(0, 0, 1).Unix(), Hidden: hidden, Loc: time.Local}
	people := []string{}
	everyone := p.admin || p.can("history.everyone")
	if users, err := s.visibleUsers(ctx); err == nil {
		q.Visible = []string{}
		for _, u := range users {
			q.Visible = append(q.Visible, u.Name)
			if everyone {
				people = append(people, u.Name)
			}
		}
	}
	tm.mark("people")
	// Sonarr and Radarr are asked for their disks meanwhile: they can take seconds.
	disks := []core.Disk{}
	asked := make(chan []core.Disk, 1)
	if len(hidden) == 0 { // a disk's path can name a library
		go func() { asked <- s.eng.Disks(ctx) }()
	} else {
		asked <- disks
	}
	q.Step = tm.mark
	rep, err := s.st.Report(ctx, q)
	if err != nil {
		s.fail(w, err)
		return
	}
	out := M{"from": from.Format(reportDay), "to": to.Format(reportDay), "user": user, "everyone": everyone, "people": people, "report": rep}
	if user == noPlexUser {
		out["user"] = ""
		out["unlinked"] = true // nobody's plays are theirs yet
	}
	storage, ready := s.st.StorageNow(ctx, hidden)
	out["storage"], out["storageReady"] = storage, ready
	tm.mark("storage")
	out["disks"] = <-asked
	tm.mark("disks")
	tm.header(w)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
	tm.logIfSlow(s.log, "reports")
}
