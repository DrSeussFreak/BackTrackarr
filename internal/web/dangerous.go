package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The Dangerous page erases data for good: whole sections, for some people
// or everyone, and duplicate plays. Every action shows what it would remove
// first, needs a typed confirmation, and makes a backup before it starts.
// Only BackTrackarr's own database changes; Plex, Sonarr, Radarr and
// connected services are never touched.
func (s *Server) routesDangerous(admin *http.ServeMux) {
	admin.HandleFunc("GET /settings/dangerous", s.dangerousPage)
	admin.HandleFunc("POST /settings/dangerous/purge", s.dangerousPurge)
	admin.HandleFunc("POST /settings/dangerous/dedupe", s.dangerousDedupe)
}

// The phrases typed to confirm.
const (
	purgeConfirm  = "PURGE"
	dedupeConfirm = "REMOVE DUPLICATES"
)

// dedupeWindows are the choices for how close two plays must be to count as
// one watch.
var dedupeWindows = []struct {
	Key, Name string
	D         time.Duration
}{
	{"1m", "within a minute", time.Minute},
	{"1h", "within an hour", time.Hour},
	{"6h", "within 6 hours", 6 * time.Hour},
	{"1d", "within a day", 24 * time.Hour},
}

func dedupeWindow(key string) (time.Duration, string, string) {
	for _, w := range dedupeWindows {
		if w.Key == key {
			return w.D, w.Key, w.Name
		}
	}
	w := dedupeWindows[1]
	return w.D, w.Key, w.Name
}

// dangerChoice reads who and what was chosen. everyone is true when no one
// in particular was picked; users is then nil.
func dangerChoice(q url.Values) (users []string, everyone bool, sections []string) {
	everyone = q.Get("who") != "some"
	if !everyone {
		for _, u := range q["user"] {
			if u = strings.TrimSpace(u); u != "" {
				users = append(users, u)
			}
		}
		if len(users) == 0 {
			everyone = true
		}
	}
	if everyone {
		users = nil
	}
	if q.Get("all") == "1" {
		for _, sec := range store.PurgeSections {
			sections = append(sections, sec.Key)
		}
	} else {
		sections = q["section"]
	}
	return
}

func (s *Server) dangerousPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	people, _ := s.st.PurgePeople(ctx)
	users, everyone, sections := dangerChoice(q)
	data := M{"Title": "Dangerous", "Nav": "settings", "People": people, "Sections": store.PurgeSections,
		"Everyone": everyone, "Users": users, "Chosen": sections, "All": q.Get("all") == "1",
		"PurgeConfirm": purgeConfirm, "DedupeConfirm": dedupeConfirm, "Windows": dedupeWindows,
		"Flash": takeFlash(w, r), "Jobs": s.eng.Jobs.List()}
	if q.Get("preview") == "purge" && len(sections) > 0 {
		counts, err := s.st.PurgeCounts(ctx, users, sections)
		if err != nil {
			s.fail(w, err)
			return
		}
		total := 0
		for _, c := range counts {
			if !c.Skipped {
				total += c.Rows
			}
		}
		data["Counts"], data["Total"] = counts, total
	}
	d, key, name := dedupeWindow(q.Get("window"))
	data["Window"], data["WindowName"] = key, name
	if q.Get("preview") == "dedupe" {
		dups, err := s.st.DuplicatePlays(ctx, users, d)
		if err != nil {
			s.fail(w, err)
			return
		}
		data["Dups"], data["DupCount"], data["Deduped"] = dups[:min(len(dups), 100)], len(dups), true
	}
	s.render(w, "dangerous", data)
}

// dangerBack is the page again with the same choices, for the next step.
func dangerBack(form url.Values, preview string) string {
	q := url.Values{}
	for _, k := range []string{"who", "user", "section", "all", "window"} {
		if v, ok := form[k]; ok {
			q[k] = v
		}
	}
	if preview != "" {
		q.Set("preview", preview)
	}
	return "/settings/dangerous?" + q.Encode()
}

func whoText(users []string) string {
	if len(users) == 0 {
		return "everyone"
	}
	return strings.Join(users, ", ")
}

func (s *Server) dangerousPurge(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	users, _, sections := dangerChoice(r.PostForm)
	if len(sections) == 0 {
		s.flash(w, r, dangerBack(r.PostForm, ""), "Choose at least one thing to purge.")
		return
	}
	if strings.TrimSpace(r.PostFormValue("confirm")) != purgeConfirm {
		s.flash(w, r, dangerBack(r.PostForm, "purge"), "Nothing was purged. Type "+purgeConfirm+" exactly to confirm.")
		return
	}
	name := fmt.Sprintf("purge %s: %s", strings.Join(sections, ", "), whoText(users))
	s.eng.Jobs.Start(s.eng.Context(), name, func(ctx context.Context, report func(string)) error {
		report("backing up first")
		if err := s.eng.BackupNow(ctx, report); err != nil {
			return fmt.Errorf("nothing was purged, because the backup first failed: %w", err)
		}
		done, err := s.st.Purge(ctx, users, sections, report)
		total := 0
		for _, n := range done {
			total += n
		}
		if err != nil {
			return fmt.Errorf("stopped after removing %d rows: %w", total, err)
		}
		report(fmt.Sprintf("done: %d rows removed for %s; a backup from just before is on the Health page", total, whoText(users)))
		s.log.Warn("purge", "sections", sections, "users", whoText(users), "rows", total)
		return nil
	})
	s.flash(w, r, "/settings/dangerous", "Purge started. A backup is made first. Progress is under Jobs below.")
}

func (s *Server) dangerousDedupe(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	users, _, _ := dangerChoice(r.PostForm)
	if strings.TrimSpace(r.PostFormValue("confirm")) != dedupeConfirm {
		s.flash(w, r, dangerBack(r.PostForm, "dedupe"), "Nothing was removed. Type "+dedupeConfirm+" exactly to confirm.")
		return
	}
	d, _, wname := dedupeWindow(r.PostFormValue("window"))
	s.eng.Jobs.Start(s.eng.Context(), "remove duplicate plays: "+whoText(users), func(ctx context.Context, report func(string)) error {
		dups, err := s.st.DuplicatePlays(ctx, users, d)
		if err != nil {
			return err
		}
		if len(dups) == 0 {
			report("no duplicate plays " + wname)
			return nil
		}
		report("backing up first")
		if err := s.eng.BackupNow(ctx, report); err != nil {
			return fmt.Errorf("nothing was removed, because the backup first failed: %w", err)
		}
		ids := make([]int64, len(dups))
		for i, p := range dups {
			ids[i] = p.ID
		}
		n, err := s.st.RemovePlays(ctx, ids)
		if err != nil {
			return fmt.Errorf("stopped after removing %d: %w", n, err)
		}
		report(fmt.Sprintf("done: %d duplicate plays removed (%s), the first of each kept", n, wname))
		return nil
	})
	s.flash(w, r, "/settings/dangerous", "Removing duplicates. A backup is made first. Progress is under Jobs below.")
}
