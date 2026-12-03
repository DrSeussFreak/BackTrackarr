package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

func (s *Server) routesNotify(admin *http.ServeMux) {
	admin.HandleFunc("GET /notifications", s.notifyPage)
	admin.HandleFunc("POST /notifications", s.notifySave)
	admin.HandleFunc("POST /notifications/channel", s.notifyAddChannel)
	admin.HandleFunc("POST /notifications/channel/remove", s.notifyRemoveChannel)
	admin.HandleFunc("POST /notifications/test", s.notifyTest)
}

type notifyChannelRow struct {
	ID, Name, Shown string
	Failing         int
}

type notifyEventRow struct {
	core.NotifyEventInfo
	Rule core.NotifyRule
}

func (s *Server) notifyPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	set := s.eng.NotifySettings(ctx)
	var chans []notifyChannelRow
	for _, c := range set.Channels {
		// The webhook address is a secret: show only enough to tell them apart.
		shown := c.URL
		if i := strings.LastIndex(shown, "/"); i > 0 {
			shown = shown[:i+1] + "…"
		}
		chans = append(chans, notifyChannelRow{ID: c.ID, Name: c.Name, Shown: shown, Failing: s.eng.ChannelFailing(ctx, c.ID)})
	}
	var events []notifyEventRow
	for _, ev := range core.NotifyEvents {
		events = append(events, notifyEventRow{ev, set.Rules[ev.ID]})
	}
	s.render(w, "notifications", M{"Title": "Notifications", "Nav": "notifications", "Channels": chans, "Events": events,
		"DigestHour": set.DigestHour, "People": s.knownUsers(ctx), "HasBase": s.cfg.BaseURL != "", "Flash": takeFlash(w, r)})
}

func (s *Server) notifyAddChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name, hook := strings.TrimSpace(r.FormValue("name")), strings.TrimSpace(r.FormValue("url"))
	if !core.ValidWebhook(hook) {
		s.flash(w, r, "/notifications", "That isn't a Discord webhook address. In Discord: channel settings, Integrations, Webhooks, New Webhook, Copy Webhook URL.")
		return
	}
	if name == "" {
		name = "Discord"
	}
	set := s.eng.NotifySettings(ctx)
	set.Channels = append(set.Channels, core.NotifyChannel{Name: name, URL: hook})
	if err := s.eng.SetNotifySettings(ctx, set); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/notifications", "Added "+name+". Press Test to check it, then choose which notifications go there.")
}

func (s *Server) notifyRemoveChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	set := s.eng.NotifySettings(ctx)
	id := r.FormValue("id")
	out := set.Channels[:0]
	for _, c := range set.Channels {
		if c.ID != id {
			out = append(out, c)
		}
	}
	set.Channels = out
	for k, rule := range set.Rules {
		if rule.Channel == id {
			rule.Channel, rule.On = "", false
			set.Rules[k] = rule
		}
	}
	if err := s.eng.SetNotifySettings(ctx, set); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/notifications", "Removed. Notifications that went there are off until you choose another channel.")
}

func (s *Server) notifyTest(w http.ResponseWriter, r *http.Request) {
	if err := s.eng.TestNotify(r.Context(), r.FormValue("id")); err != nil {
		s.flash(w, r, "/notifications", "Not sent: "+err.Error()+".")
		return
	}
	s.flash(w, r, "/notifications", "Sent. Check the Discord channel.")
}

func (s *Server) notifySave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/notifications", "Could not read the form.")
		return
	}
	set := s.eng.NotifySettings(ctx)
	if h, err := strconv.Atoi(r.FormValue("digest_hour")); err == nil && h >= 0 && h < 24 {
		set.DigestHour = h
	}
	on := 0
	for _, ev := range core.NotifyEvents {
		rule := core.NotifyRule{On: r.PostForm.Get("on|"+ev.ID) == "1", Channel: r.PostForm.Get("channel|" + ev.ID),
			Mention: strings.TrimSpace(r.PostForm.Get("mention|" + ev.ID))}
		if ev.PerPerson {
			rule.People = r.PostForm["people|"+ev.ID]
		}
		if rule.On {
			on++
		}
		set.Rules[ev.ID] = rule
	}
	if err := s.eng.SetNotifySettings(ctx, set); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/notifications", "Saved. "+strconv.Itoa(on)+plural(on, " kind of notification is", " kinds of notification are")+" on.")
}
