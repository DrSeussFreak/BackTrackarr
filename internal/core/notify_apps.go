package core

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Notices from every other app. Sonarr, Radarr and Whisparr report through
// their own webhook (notify_arr.go). Any other app that can call a webhook,
// or that sends through Apprise, reports through /webhook/app/<name>/<token>:
// Lidarr, Readarr and Prowlarr in the same shape as Sonarr; Bazarr, Jellyseerr,
// Tautulli, SABnzbd and anything else as a title and a message. Audiobookshelf
// takes this address as its Apprise API server and sends {urls, title, body}. Plex reports through
// the webhook it already sends. Each has its own channel on Notifications.

// AppKeyPrefix marks a sender that isn't a Sonarr, Radarr or Whisparr
// instance in NotifySettings.Arr, so a name can never clash with one.
const AppKeyPrefix = "app:"

const appSeenKV = "notify|appseen|"

// AppSender is one app that can report here.
type AppSender struct {
	ID, Name string
	Steps    string // where in the app to paste the address; "" needs none
	Scheme   string // put before the address in place of http, for Apprise
	Triggers []ArrTriggerInfo
	LastSeen int64
	Connect  bool // BackTrackarr can set the app up itself, from a button
}

// Key is the sender's key in NotifySettings.Arr.
func (a AppSender) Key() string { return AppKeyPrefix + a.ID }

var otherTrigger = []ArrTriggerInfo{{"other", "Everything it sends", "Each message the app sends here.", 0x58a6ff}}

var plexTriggers = []ArrTriggerInfo{
	{"backup", "Database backup finished", "Plex made its scheduled copy of its database.", 0x3fb950},
	{"health", "Database problem", "Plex found its database damaged.", 0xf85149},
	{"device", "New device", "A device signed in to your server for the first time.", 0xd29922},
	{"added", "New in the library", "Something was added to a library. Off unless you tick it: new episodes are already announced above.", 0xa371f7},
}

// AppSenders lists the apps that can report, connected ones first and a
// catch-all last.
func (e *Engine) AppSenders(ctx context.Context) []AppSender {
	if l := lookOf(ctx); l != nil {
		return l.senders()
	}
	m := e.cfg.More
	var out []AppSender
	add := func(on bool, a AppSender) {
		if on {
			if v, _ := e.st.GetKV(ctx, appSeenKV+a.ID); v != "" {
				a.LastSeen, _ = strconv.ParseInt(v, 10, 64)
			}
			out = append(out, a)
		}
	}
	arrSteps := func(name string) string {
		return "In " + name + ": Settings, Connect, +, Webhook. Paste this as the URL, tick everything you want to hear about, and save."
	}
	add(e.cfg.PlexURL != "", AppSender{ID: "plex", Name: "Plex", Triggers: plexTriggers})
	// Each copy has an address and a row of its own, under its own name, so a
	// notice says which one it came from.
	copies := func(first bool, id, name string, a AppSender) {
		slot := strings.ToUpper(id)
		for n := 1; n <= 9; n++ {
			c, on := a, first
			c.ID, c.Name = id, name
			if n > 1 {
				slot = strings.ToUpper(id) + "_" + strconv.Itoa(n)
				c.ID, c.Name, on = id+"-"+strconv.Itoa(n), name+" "+strconv.Itoa(n), config.Value(slot+"_URL") != ""
			}
			if given := strings.TrimSpace(config.Value(slot + "_NAME")); given != "" {
				c.Name = given
			}
			add(on, c)
		}
	}
	copies(m.LidarrURL != "", "lidarr", "Lidarr", AppSender{Steps: arrSteps("Lidarr"), Triggers: TriggersFor("lidarr")})
	copies(m.ReadarrURL != "", "readarr", "Readarr", AppSender{Steps: arrSteps("Readarr"), Triggers: TriggersFor("readarr")})
	copies(m.ProwlarrURL != "", "prowlarr", "Prowlarr", AppSender{Steps: arrSteps("Prowlarr"), Triggers: TriggersFor("prowlarr")})
	copies(m.BazarrURL != "", "bazarr", "Bazarr", AppSender{Scheme: "json", Triggers: otherTrigger,
		Steps: "In Bazarr: Settings, Notifications, pick JSON, paste this, and save."})
	add(e.cfg.SeerrURL != "", AppSender{ID: "seerr", Name: "Jellyseerr or Overseerr", Triggers: otherTrigger,
		Steps: "In Jellyseerr or Overseerr: Settings, Notifications, Webhook. Paste this as the Webhook URL, leave the rest as it is, and tick the kinds you want."})
	add(e.cfg.TautulliURL != "", AppSender{ID: "tautulli", Name: "Tautulli", Triggers: tautulliTriggers, Connect: e.cfg.TautulliKey != "",
		Steps: `Press Connect it and BackTrackarr sets Tautulli up for you. By hand instead: in Tautulli, Settings, Notification Agents, add Webhook, paste this, method POST, and under Data give each trigger a JSON body like {"title": "…", "message": "…"}. A trigger with nothing under Data sends an empty message, which can't be announced.`})
	add(m.SabnzbdURL != "", AppSender{ID: "sabnzbd", Name: "SABnzbd", Scheme: "json", Triggers: otherTrigger,
		Steps: "In SABnzbd: Config, Notifications, tick Enable Apprise notifications, paste this under Default Apprise URLs, tick what you want to hear about, and save."})
	add(e.cfg.Shelf.AudiobookshelfURL != "", AppSender{ID: "audiobookshelf", Name: "Audiobookshelf", Triggers: otherTrigger,
		Steps: "In Audiobookshelf: Settings, Notifications. Paste this as the Apprise API URL and save. Then press Create for each kind you want (a new podcast episode, a backup finished or failed), type json://backtrackarr under Apprise URLs, and save. BackTrackarr is the one listening, so that address only has to be there."})
	add(true, AppSender{ID: "other", Name: "Any other app", Triggers: otherTrigger,
		Steps: `For anything else that can call a webhook or uses Apprise (json://): paste this, with "other" changed to the app's name. Send JSON with a title and a message.`})
	return out
}

// SenderTriggers is the triggers a key in NotifySettings.Arr can have.
func (e *Engine) SenderTriggers(ctx context.Context, key string) []ArrTriggerInfo {
	id, ok := strings.CutPrefix(key, AppKeyPrefix)
	if !ok {
		for _, in := range e.cfg.Arr {
			if in.Name == key {
				return TriggersFor(in.Kind)
			}
		}
		return ArrTriggers
	}
	for _, a := range e.AppSenders(ctx) {
		if a.ID == id {
			return a.Triggers
		}
	}
	return otherTrigger
}

// AppHookURL is the address an app sends to.
func AppHookURL(base, id, token string) string { return base + "/webhook/app/" + id + "/" + token }

// AppEvent takes one message from an app and announces it if that app's
// notices are on. An app with no row of its own comes under "Any other app".
func (e *Engine) AppEvent(ctx context.Context, name string, body []byte) string {
	return e.AppEventAs(ctx, name, body, "")
}

// AppEventAs is AppEvent with the trigger an app named outside the body:
// Tautulli's TautulliActionHeader.
func (e *Engine) AppEventAs(ctx context.Context, name string, body []byte, action string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	sender := AppSender{ID: "other", Name: name}
	for _, a := range e.AppSenders(ctx) {
		if a.ID == name && a.ID != "plex" {
			sender = a
		}
	}
	_ = e.st.SetKV(ctx, appSeenKV+sender.ID, strconv.FormatInt(time.Now().Unix(), 10))
	if b := strings.TrimSpace(string(body)); sender.ID == "tautulli" && (len(b) < 3 || b == "null") { // nothing, "{}" or "null"
		if n, trigger, ok := tautulliEmpty(strings.TrimSpace(action)); ok {
			if !e.sendFrom(ctx, sender.Key(), trigger, n) {
				return "received; that kind of notice is off"
			}
			return "announced"
		}
		e.noteSkipped(ctx, sender.Name, "Tautulli sent a message with nothing in it",
			"It didn't say which trigger it was. Tautulli does that for its Test button, and for a trigger whose Data box is empty. Press Connect it again beside Tautulli on Notifications so every trigger says what happened")
		return "received, but empty: press Connect it beside Tautulli on Notifications so it says what happened"
	}
	if n, trigger, ok := tautulliNotice(body); ok && sender.ID == "tautulli" {
		if !e.sendFrom(ctx, sender.Key(), trigger, n) {
			return "received; that kind of notice is off"
		}
		return "announced"
	}
	n, trigger, ok := arrNotice(sender.Name, body)
	if ok {
		n.raw = body // Lidarr, Readarr and Prowlarr send what Sonarr does
	}
	if !ok || trigger == "other" {
		if n, ok = plainNotice(sender.Name, body); !ok {
			e.noteSkipped(ctx, sender.Name, "A message with no title or text", "There was nothing in it to announce")
			return "received, nothing to announce"
		}
		trigger = "other"
	}
	if !e.sendFrom(ctx, sender.Key(), trigger, n) {
		return "received; its notices are off"
	}
	return "announced"
}

// heldBack says why a kind goes nowhere, in terms of the switch to change.
func heldBack(set NotifySettings, key, label string) string {
	if set.Muted[key] {
		return "You muted \"" + label + "\""
	}
	for _, c := range set.Connections {
		if c.Kind == ConnHere && !c.On {
			return "BackTrackarr is switched off on Notifications"
		}
	}
	return "\"" + label + "\" isn't ticked under BackTrackarr on Notifications"
}

func (e *Engine) kindLabel(ctx context.Context, key, trigger string) string {
	for _, info := range e.SenderTriggers(ctx, key) {
		if info.ID == trigger {
			return info.Label
		}
	}
	return trigger
}

// sendFrom queues a notice under one sender's rule. false: it is off.
func (e *Engine) sendFrom(ctx context.Context, key, trigger string, n Notice) bool {
	if e.repeated(n.repeat) {
		return true // announced a moment ago; see arrRepeatKeys
	}
	n.mute = key + "|" + trigger
	set := e.NotifySettings(ctx)
	rule := set.Arr[key]
	n.noMain = !set.discordWants(n.mute) || rule.Channel == "" && rule.Triggers[trigger].Channel == ""
	if n.noMain && len(e.connectionsFor(set, n)) > 0 {
		e.Notify(n) // not for Discord, but wanted elsewhere
		return true
	}
	t := rule.Triggers[trigger]
	if n.noMain {
		// Nobody wants it, but it is still written down, so "did it arrive?"
		// has an answer. Repeats for the same reason keep one line.
		e.logNotice(ctx, n, "", "not sent", heldBack(set, n.mute, e.kindLabel(ctx, key, trigger)))
		return false
	}
	n.Channel, n.Mention = rule.Channel, rule.Mention
	if t.Channel != "" {
		n.Channel = t.Channel
	}
	e.Notify(n)
	return true
}

// plainNotice reads a message that is a title and some text: Apprise's JSON
// and form shapes, Jellyseerr's webhook, or any JSON with fields named the
// usual things. Plain text becomes the message itself.
func plainNotice(from string, body []byte) (Notice, bool) {
	n := Notice{Event: "app", Color: 0x58a6ff}
	fields := map[string]string{}
	var obj map[string]any
	if json.Unmarshal(body, &obj) == nil {
		for k, v := range obj {
			if s, ok := v.(string); ok {
				fields[strings.ToLower(k)] = strings.TrimSpace(s)
			}
		}
	} else if q, err := url.ParseQuery(string(body)); err == nil && (q.Get("title") != "" || q.Get("message") != "" || q.Get("body") != "") {
		for k := range q {
			fields[strings.ToLower(k)] = strings.TrimSpace(q.Get(k))
		}
	} else {
		fields["message"] = strings.TrimSpace(string(body))
	}
	first := func(keys ...string) string {
		for _, k := range keys {
			if fields[k] != "" {
				return fields[k]
			}
		}
		return ""
	}
	n.Title = first("title", "subject", "event", "notification_type", "name")
	n.Description = first("message", "body", "text", "description", "content")
	if ev := first("event"); ev != "" && ev != n.Title { // Jellyseerr: "Request Approved" and the title's name
		n.Title = ev + ": " + n.Title
	}
	switch strings.ToLower(first("type", "level", "severity")) {
	case "failure", "error", "critical":
		n.Color = 0xf85149
	case "warning":
		n.Color = 0xd29922
	case "success":
		n.Color = 0x3fb950
	}
	if n.Title == "" && n.Description == "" {
		return n, false
	}
	if n.Title == "" {
		n.Title = "From " + from
	}
	n.Fields = [][2]string{{"From", from}}
	return n, true
}

// plexNotice announces the events Plex's own webhook carries that nothing
// else here does: its database backup, a damaged database, a new device,
// and, when asked for, something new in a library.
func (e *Engine) plexNotice(ctx context.Context, raw []byte) {
	var p struct {
		Event  string `json:"event"`
		Server struct {
			Title string `json:"title"`
		} `json:"Server"`
		Player struct {
			Title string `json:"title"`
		} `json:"Player"`
		Account struct {
			Title string `json:"title"`
		} `json:"Account"`
		Metadata struct {
			Type, Title, GrandparentTitle, LibrarySectionTitle string
			Year                                               int
		} `json:"Metadata"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return
	}
	n := Notice{Event: "app", Fields: [][2]string{{"From", "Plex"}, {"Server", p.Server.Title}}}
	trigger := ""
	switch p.Event {
	case "admin.database.backup":
		trigger, n.Title, n.Color = "backup", "Plex backed up its database", 0x3fb950
	case "admin.database.corrupted":
		trigger, n.Title, n.Color = "health", "Plex found its database damaged", 0xf85149
		n.Description = "Open Plex and check its alerts. A recent backup may be needed."
	case "device.new":
		trigger, n.Title, n.Color = "device", "A new device signed in to Plex", 0xd29922
		n.Fields = append(n.Fields, [2]string{"Device", p.Player.Title}, [2]string{"Who", p.Account.Title})
	case "library.new":
		trigger, n.Color = "added", 0xa371f7
		name := p.Metadata.Title
		if p.Metadata.GrandparentTitle != "" {
			name = p.Metadata.GrandparentTitle + ": " + name
		}
		if p.Metadata.Year > 0 && p.Metadata.Type == "movie" {
			name += " (" + strconv.Itoa(p.Metadata.Year) + ")"
		}
		n.Title = "New in Plex: " + name
		n.Fields = append(n.Fields, [2]string{"Library", p.Metadata.LibrarySectionTitle})
	default:
		return
	}
	e.sendFrom(ctx, AppKeyPrefix+"plex", trigger, n)
}

// BackupStatus is when the last backup was made and the newest copy that
// passed its check, for other apps that show it.
func (e *Engine) BackupStatus(ctx context.Context) (lastAt int64, lastGood string) {
	return e.lastBackupAt(ctx), e.lastGoodBackup(ctx)
}
