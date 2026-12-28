package web

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

func (s *Server) routesNotify(admin *routeMux) {
	admin.HandleFunc("GET /notifications", s.notifyPage)
	admin.HandleFunc("POST /notifications", s.notifySave)
	admin.HandleFunc("POST /notifications/channel", s.notifyAddChannel)
	admin.HandleFunc("POST /notifications/channel/remove", s.notifyRemoveChannel)
	admin.HandleFunc("POST /notifications/test", s.notifyTest)
	admin.HandleFunc("POST /notifications/discord", s.notifyBotToken)
	admin.HandleFunc("POST /notifications/discord/add", s.notifyUseChannel)
	admin.HandleFunc("POST /notifications/arr/hook", s.notifyArrHook)
	admin.HandleFunc("POST /notifications/app/connect", s.notifyAppConnect)
	admin.HandleFunc("POST /notifications/mute", s.notifyMute)
	admin.HandleFunc("POST /notifications/limits", s.notifyLimits)
	admin.HandleFunc("GET /api/notices", s.apiNotices)
	s.routesNotifyConnections(admin)
	s.routesNotices(admin)
	s.registerUpgrades(admin)
	s.registerAppUpdates(admin)
}

// discordPick marks a channel picker's value as a Discord channel that isn't
// in the list yet.
const discordPick = "discord:"

// notifyArrRow is one Sonarr, Radarr or Whisparr on the page.
type notifyArrRow struct {
	Name, Kind string
	Key        string // its key in the saved settings and the form
	App        bool   // not a Sonarr, Radarr or Whisparr instance
	Address    string // where the app sends to; "" needs none
	Steps      string
	CanConnect bool   // a button sets the app up
	ID         string // the app's id, for that button
	LastSeen   int64
	Rule       core.ArrNotify
	Hook       core.ArrHook
	Triggers   []notifyTriggerRow
}

type notifyTriggerRow struct {
	core.ArrTriggerInfo
	Rule core.ArrTriggerRule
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
	ctx := s.eng.NoticeLook(r.Context())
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
		rule, ok := set.Rules[ev.ID]
		if !ok && core.NotifyOnByDefault(ev.ID) {
			rule.On = true // shown as it behaves
		}
		events = append(events, notifyEventRow{ev, rule})
	}
	// Each instance, with whether it sends its events here at all.
	hooks := map[string]core.ArrHook{}
	for _, h := range s.eng.ArrHooks(ctx, s.privateURL(r)) {
		hooks[h.Instance] = h
	}
	var arrs []notifyArrRow
	for _, in := range s.cfg.Arr {
		row := notifyArrRow{Name: in.Name, Key: in.Name, Kind: in.Kind, Rule: set.Arr[in.Name], Hook: hooks[in.Name]}
		for _, t := range core.TriggersFor(in.Kind) {
			row.Triggers = append(row.Triggers, notifyTriggerRow{t, row.Rule.Triggers[t.ID]})
		}
		arrs = append(arrs, row)
	}
	// Every other app that can report here.
	for _, a := range s.eng.AppSenders(ctx) {
		row := notifyArrRow{Name: a.Name, Key: a.Key(), App: true, Rule: set.Arr[a.Key()], Steps: a.Steps, LastSeen: a.LastSeen, CanConnect: a.Connect, ID: a.ID}
		if a.Steps != "" {
			row.Address = core.AppHookURL(s.privateURL(r), a.ID, s.cfg.WebhookToken)
			if a.Scheme != "" { // Apprise: json:// for http, jsons:// for https
				row.Address = strings.Replace(strings.Replace(row.Address, "https://", a.Scheme+"s://", 1), "http://", a.Scheme+"://", 1)
			}
		}
		for _, t := range a.Triggers {
			tr, saved := row.Rule.Triggers[t.ID]
			if !saved && core.QuietUnlessTicked(a.Key(), t.ID) {
				tr.Off = true // chatty, or already announced another way
			}
			row.Triggers = append(row.Triggers, notifyTriggerRow{t, tr})
		}
		arrs = append(arrs, row)
	}
	// Your Discord channels, when a bot token lets them be read.
	// The pickers list the channels A to Z, after the first one, which is
	// where anything with no channel of its own goes.
	picks := append([]notifyChannelRow(nil), chans...)
	if len(picks) > 2 {
		sort.SliceStable(picks[1:], func(i, j int) bool {
			return strings.ToLower(strings.TrimLeft(picks[1+i].Name, "#")) < strings.ToLower(strings.TrimLeft(picks[1+j].Name, "#"))
		})
	}
	data := M{"Title": "Notifications", "Nav": "notifications", "Channels": chans, "Picks": picks, "Recent": s.recentNoticeRows(ctx), "Events": events, "Arrs": arrs,
		"DigestHour": set.DigestHour, "People": s.knownUsers(ctx), "HasBase": s.cfg.BaseURL != "", "Flash": takeFlash(w, r),
		"HasBot": set.BotToken != "", "PickGroups": channelGroups(set.Channels, nil)}
	data["CanSet"] = permsIn(ctx).can("settings")
	data["Discord"] = len(set.Channels) > 0 || set.BotToken != "" // in the menu only while it is used, like the others
	data["Here"], data["Sections"] = s.connSections(ctx, set)
	kinds, everything := s.eng.NoticeKinds(ctx), core.NotifyConnection{Send: core.SendAll}
	data["AllKinds"], data["LibraryKinds"] = connApps(kinds, set, everything, false), connApps(kinds, set, everything, true)
	if len(chans) > 0 {
		data["DefaultChannel"] = chans[0].ID // where anything with no channel of its own goes
	}
	if set.BotToken != "" {
		dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		servers, err := s.eng.DiscordServersKept(dctx)
		if err != nil {
			data["BotProblem"] = strings.ToUpper(err.Error()[:1]) + err.Error()[1:] + "."
		}
		data["Servers"] = servers
		// Channels not in the list yet can be chosen straight from any
		// channel picker; saving makes the webhook then.
		have := map[string]bool{}
		for _, c := range set.Channels {
			have[c.DiscordID] = true
		}
		var fresh []M
		for _, sv := range servers {
			for _, c := range sv.Channels {
				if !have[c.ID] {
					label := "#" + c.Name
					if len(servers) > 1 {
						label += " (" + sv.Name + ")"
					}
					fresh = append(fresh, M{"Value": discordPick + c.ID, "Label": label})
				}
			}
		}
		data["DiscordNew"] = fresh
		data["PickGroups"] = channelGroups(set.Channels, servers)
		if invite, err := s.eng.DiscordInvite(dctx); err == nil {
			data["Invite"] = invite
			data["InviteFull"], _ = s.eng.DiscordInviteFull(dctx)
		}
		cancel()
	}
	s.render(w, "notifications", data)
}

// notifyBotToken saves (or, left blank with forget ticked, removes) the bot
// token that lets BackTrackarr read the Discord channel list.
func (s *Server) notifyBotToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	set := s.eng.NotifySettings(ctx)
	token := strings.TrimSpace(r.FormValue("token"))
	if r.FormValue("forget") == "1" {
		token = ""
	} else if token == "" || strings.ContainsAny(token, " \t\r\n") {
		s.flash(w, r, "/notifications", "Paste the bot's token first.")
		return
	}
	set.BotToken = token
	if err := s.eng.SetNotifySettings(ctx, set); err != nil {
		s.fail(w, err)
		return
	}
	if token == "" {
		s.flash(w, r, "/notifications", "Forgotten. The channels you already added keep working.")
		return
	}
	s.flash(w, r, "/notifications", "Saved. If the bot isn't in your server yet, use the invite link, then pick a channel.")
}

// notifyUseChannel adds a channel picked from the list Discord gave.
func (s *Server) notifyUseChannel(w http.ResponseWriter, r *http.Request) {
	ch, err := s.eng.DiscordUseChannel(r.Context(), r.FormValue("channel"))
	if err != nil {
		s.flash(w, r, "/notifications", "Not added: "+err.Error()+".")
		return
	}
	s.flash(w, r, "/notifications", "Added "+ch.Name+". Choose what goes there below.")
}

// notifyArrHook points one instance's webhook here with every trigger on.
// That changes the other app's settings, so it only runs from its button.
func (s *Server) notifyArrHook(w http.ResponseWriter, r *http.Request) {
	instance := r.FormValue("instance")
	if err := s.eng.SetArrHook(r.Context(), instance, s.privateURL(r)); err != nil {
		s.flash(w, r, "/notifications", strings.ToUpper(err.Error()[:1])+err.Error()[1:]+".")
		return
	}
	s.log.Info("arr webhook set from notifications", "instance", instance)
	s.flash(w, r, "/notifications", instance+" now tells BackTrackarr everything it does.")
}

// notifyAppConnect sets an app up to report here, for the apps whose own
// API allows it. Today that is Tautulli.
func (s *Server) notifyAppConnect(w http.ResponseWriter, r *http.Request) {
	if r.FormValue("app") != "tautulli" {
		s.flash(w, r, "/notifications", "That app has to be connected by hand: open How to connect it.")
		return
	}
	hook := core.AppHookURL(s.privateURL(r), "tautulli", s.cfg.WebhookToken)
	if err := s.eng.ConnectTautulli(r.Context(), hook); err != nil {
		s.flash(w, r, "/notifications", "Tautulli wasn't connected: "+err.Error()+".")
		return
	}
	s.log.Info("tautulli webhook set from notifications")
	s.flash(w, r, "/notifications", "Tautulli now tells BackTrackarr what happens. Tick what to send under each place it goes.")
}

// recentNoticeRow is one of the latest notices, with its Mute button.
type recentNoticeRow struct {
	core.NoticeLog
	Kind      string // what Mute switches, as the page names it
	Muted, Ok bool
}

func (s *Server) recentNoticeRows(ctx context.Context) []recentNoticeRow {
	var out []recentNoticeRow
	for _, l := range s.noticesFor(ctx, permsIn(ctx)) {
		row := recentNoticeRow{NoticeLog: l}
		row.Kind, row.Muted, row.Ok = s.eng.MuteInfo(ctx, l.Mute)
		out = append(out, row)
	}
	return out
}

// notifyMute turns one kind of notice off, or back on, from the list of
// latest notices.
func (s *Server) notifyMute(w http.ResponseWriter, r *http.Request) {
	ctx, mute, off := r.Context(), r.FormValue("mute"), r.FormValue("off") == "1"
	label, _, ok := s.eng.MuteInfo(ctx, mute)
	if !ok {
		s.flash(w, r, "/notifications#recent", "That kind of notice can't be muted from here: untick it further down instead.")
		return
	}
	if err := s.eng.SetMuted(ctx, mute, off); err != nil {
		s.fail(w, err)
		return
	}
	from, _, _ := strings.Cut(mute, "|")
	for _, a := range s.eng.AppSenders(ctx) {
		if a.Key() == from {
			from = a.Name
		}
	}
	if from == "event" {
		from = "BackTrackarr"
	}
	if off {
		s.flash(w, r, "/notifications#recent", "Muted \u201c"+label+"\u201d from "+from+". It isn't shown any more, unless something is critical. Turn it back on in Notices by app, in the notification center.")
		return
	}
	s.flash(w, r, "/notifications#recent", "\u201c"+label+"\u201d from "+from+" is on again.")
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
	for name, a := range set.Arr {
		if a.Channel == id {
			a.Channel, a.On = "", false
		}
		for t, tr := range a.Triggers {
			if tr.Channel == id {
				tr.Channel = "" // back to the instance's own channel
				a.Triggers[t] = tr
			}
		}
		set.Arr[name] = a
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
	// A channel picked straight from Discord is added first (its webhook
	// made if there isn't one), and the pick becomes that channel.
	added := map[string]string{}
	for key, vals := range r.PostForm {
		if !strings.HasPrefix(key, "channel|") && !strings.HasPrefix(key, "arr_channel|") && !strings.HasPrefix(key, "arr_tc|") {
			continue
		}
		for i, v := range vals {
			id, ok := strings.CutPrefix(v, discordPick)
			if !ok {
				continue
			}
			if added[id] == "" {
				ch, err := s.eng.DiscordUseChannel(ctx, id)
				if err != nil {
					s.flash(w, r, "/notifications", "Not saved: that Discord channel couldn't be added, "+err.Error()+".")
					return
				}
				added[id] = ch.ID
			}
			vals[i] = added[id]
		}
	}
	set := s.eng.NotifySettings(ctx)
	on := 0
	for _, ev := range core.NotifyEvents {
		rule := core.NotifyRule{On: r.PostForm.Get("on|"+ev.ID) == "1", Channel: r.PostForm.Get("channel|" + ev.ID),
			Mention: strings.TrimSpace(r.PostForm.Get("mention|" + ev.ID)), People: set.Rules[ev.ID].People}
		if rule.On {
			on++
		}
		if rule.On { // ticked again: that undoes a mute
			delete(set.Muted, "event|"+ev.ID)
		}
		set.Rules[ev.ID] = rule
	}
	// Each instance's own events. Only instances the form carried change.
	valid := map[string]bool{}
	for _, c := range set.Channels {
		valid[c.ID] = true
	}
	arrOn := 0
	for _, name := range r.PostForm["arr"] {
		if set.Arr == nil {
			set.Arr = map[string]core.ArrNotify{}
		}
		a := core.ArrNotify{On: r.PostForm.Get("arr_on|"+name) == "1", Channel: r.PostForm.Get("arr_channel|" + name),
			Mention: strings.TrimSpace(r.PostForm.Get("arr_mention|" + name)), Triggers: map[string]core.ArrTriggerRule{}}
		if !valid[a.Channel] {
			// Without Discord, "on" still counts for the connections.
			a.Channel, a.On = "", a.On && len(valid) == 0 && len(set.Connections) > 0
		}
		for _, t := range s.eng.SenderTriggers(ctx, name) {
			tr := core.ArrTriggerRule{Off: r.PostForm.Get("arr_t|"+name+"|"+t.ID) != "1", Channel: r.PostForm.Get("arr_tc|" + name + "|" + t.ID)}
			if !valid[tr.Channel] {
				tr.Channel = ""
			}
			if !tr.Off {
				delete(set.Muted, name+"|"+t.ID)
			}
			if tr.Off || tr.Channel != "" {
				a.Triggers[t.ID] = tr
			}
		}
		if a.On {
			arrOn++
		}
		set.Arr[name] = a
	}
	if err := s.eng.SetNotifySettings(ctx, set); err != nil {
		s.fail(w, err)
		return
	}
	msg := "Saved. " + strconv.Itoa(on) + plural(on, " kind of notification is", " kinds of notification are") + " on."
	if arrOn > 0 {
		msg += " " + strconv.Itoa(arrOn) + plural(arrOn, " app's", " apps'") + " own events are sent too."
	}
	s.flash(w, r, "/notifications", msg)
}

// notifyLimits saves what counts for every connection: the hour of the daily
// notice, and whose plays are announced.
func (s *Server) notifyLimits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/notifications#apps", "Could not read the form.")
		return
	}
	set := s.eng.NotifySettings(ctx)
	if h, err := strconv.Atoi(r.FormValue("digest_hour")); err == nil && h >= 0 && h < 24 {
		set.DigestHour = h
	}
	for _, ev := range core.NotifyEvents {
		if !ev.PerPerson {
			continue
		}
		rule, saved := set.Rules[ev.ID]
		if !saved {
			rule.On = core.NotifyOnByDefault(ev.ID)
		}
		rule.People = r.PostForm["people|"+ev.ID]
		set.Rules[ev.ID] = rule
	}
	if err := s.eng.SetNotifySettings(ctx, set); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/notifications#apps", "Saved.")
}
