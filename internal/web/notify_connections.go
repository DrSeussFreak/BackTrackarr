package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// The connections on the Notifications page: BackTrackarr's own center,
// webhooks, Apprise and Telegram, each a section with its own list. Saved
// secrets are never shown again; a box left empty keeps what is there.

const headerKept = "(saved)" // stands for a header's value

type connKind struct {
	Key, Label string
	On         bool
}

// connBox is one field of a service. Saved: a secret that is kept and not shown.
type connBox struct {
	core.ConnField
	Value string
	Saved bool
}

// connLibrary are the kinds that say files changed.
var connLibrary = map[string]bool{"import": true, "upgrade": true, "deleted": true, "file_deleted": true}

type connApp struct {
	App   string
	On    int
	Kinds []connKind
}

type connRow struct {
	core.NotifyConnection
	New     bool
	Failing int
	Host    string // where it posts to, without what may be secret
	Headers string
	Topic   string
	Apps    []connApp
	Service *core.ConnService
	Boxes   []connBox
}

// Sends says what it sends, in a few words.
func (c connRow) Sends() string {
	switch c.Send {
	case core.SendAll:
		if c.Service != nil && c.Service.Library {
			return "Follows every file change"
		}
		return "Sends everything"
	}
	n := 0
	for _, a := range c.Apps {
		n += a.On
	}
	return "Sends " + strconv.Itoa(n) + plural(n, " kind you picked", " kinds you picked")
}

type connSection struct {
	Kind, ID, Title string
	About, Link     string
	Rows            []connRow
	Blank           connRow
}

// On is how many are switched on. One with none has no button at the top.
func (c connSection) On() int {
	n := 0
	for _, r := range c.Rows {
		if r.NotifyConnection.On {
			n++
		}
	}
	return n
}

func (s *Server) routesNotifyConnections(admin *routeMux) {
	admin.HandleFunc("POST /notifications/connection", s.notifyConnSave)
	admin.HandleFunc("POST /notifications/connection/test", s.notifyConnTest)
	admin.HandleFunc("POST /notifications/connection/remove", s.notifyConnRemove)
}

// connApps is every app's kinds, ticked as c sends them now.
func connApps(all []core.NoticeApp, set core.NotifySettings, c core.NotifyConnection, library bool) []connApp {
	var out []connApp
	for _, a := range all {
		if library && (a.Key == "event" || strings.HasPrefix(a.Key, core.AppKeyPrefix)) {
			continue
		}
		app := connApp{App: a.App}
		for _, k := range a.Kinds {
			if _, id, _ := strings.Cut(k.Key, "|"); library && !connLibrary[id] {
				continue
			}
			on := c.Sends(set, k.Key)
			if on {
				app.On++
			}
			app.Kinds = append(app.Kinds, connKind{k.Key, k.Label, on})
		}
		out = append(out, app)
	}
	return out
}

// connSections is the page's data for every kind but Discord. here is
// BackTrackarr's own, which is always there.
func (s *Server) connSections(ctx context.Context, set core.NotifySettings) (here connRow, out []connSection) {
	all := s.eng.NoticeKinds(ctx)
	row := func(c core.NotifyConnection) connRow {
		r := connRow{NotifyConnection: c, New: c.ID == "", Failing: s.eng.ChannelFailing(ctx, c.ID)}
		if u, err := url.Parse(c.URL); err == nil && u.Host != "" {
			r.Host = u.Scheme + "://" + u.Host
		}
		var lines []string
		for _, h := range c.Headers {
			lines = append(lines, h[0]+": "+headerKept)
		}
		r.Headers = strings.Join(lines, "\n")
		if c.TopicID > 0 {
			r.Topic = strconv.Itoa(c.TopicID)
		}
		all := all
		if r.New && c.Kind != core.ConnHere {
			all = nil // the page fills in the switches when it is opened
		}
		for i := range core.ConnServices {
			if core.ConnServices[i].Kind == c.Kind {
				r.Service = &core.ConnServices[i]
				for _, f := range r.Service.Fields {
					b := connBox{ConnField: f, Value: c.Fields[f.Key]}
					if r.New {
						b.Value = f.Default
					}
					if f.Type == "secret" {
						b.Saved, b.Value = b.Value != "", ""
					}
					r.Boxes = append(r.Boxes, b)
				}
			}
		}
		r.Apps = connApps(all, set, c, r.Service != nil && r.Service.Library)
		return r
	}
	here = row(core.NotifyConnection{ID: core.ConnHere, Kind: core.ConnHere, Name: "BackTrackarr", Send: core.SendAll})
	for _, k := range []connSection{{Kind: core.ConnWebhook, ID: "webhooks", Title: "Webhooks"}, {Kind: core.ConnApprise, ID: "apprise", Title: "Apprise"}, {Kind: core.ConnTelegram, ID: "telegram", Title: "Telegram"}} {
		k.Blank = row(core.NotifyConnection{Kind: k.Kind, On: true, Send: core.SendAll, Method: http.MethodPost})
		for _, c := range set.Connections {
			if c.Kind == k.Kind {
				k.Rows = append(k.Rows, row(c))
			}
		}
		out = append(out, k)
	}
	for i := range core.ConnServices {
		sv := &core.ConnServices[i]
		k := connSection{Kind: sv.Kind, ID: sv.Kind, Title: sv.Label, About: sv.About, Link: sv.Link, Blank: row(core.NotifyConnection{Kind: sv.Kind, On: true, Send: core.SendAll})}
		for _, c := range set.Connections {
			if c.Kind == k.Kind {
				k.Rows = append(k.Rows, row(c))
			}
		}
		out = append(out, k)
	}
	for _, c := range set.Connections {
		if c.Kind == core.ConnHere {
			here = row(c)
		}
	}
	return here, out
}

func (s *Server) notifyConnSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := r.ParseForm(); err != nil {
		s.flash(w, r, "/notifications", "Could not read the form.")
		return
	}
	f := func(name string) string { return strings.TrimSpace(r.PostForm.Get(name)) }
	var old core.NotifyConnection
	for _, c := range s.eng.NotifySettings(ctx).Connections {
		if c.ID != "" && c.ID == f("id") {
			old = c
		}
	}
	c := core.NotifyConnection{ID: old.ID, Kind: f("kind"), Name: f("name"), On: f("on") == "1", Send: f("send"), Kinds: map[string]bool{}}
	if old.ID != "" {
		c.Kind = old.Kind
	}
	back := "/notifications#" + map[string]string{core.ConnWebhook: "webhooks", core.ConnApprise: "apprise", core.ConnTelegram: "telegram"}[c.Kind]
	if c.Kind == core.ConnHere {
		back = "/notifications#backtrackarr"
	}
	for _, sv := range core.ConnServices {
		if sv.Kind != c.Kind {
			continue
		}
		back = "/notifications#" + sv.Kind
		c.Fields = map[string]string{}
		for _, fd := range sv.Fields {
			v := f("f_" + fd.Key)
			switch {
			case fd.Type == "secret":
				if v == "" && r.PostForm.Get("forget_"+fd.Key) != "1" {
					v = old.Fields[fd.Key]
				}
			case fd.Type == "number" && v == "":
				v = fd.Default
			case fd.Type == "check" && v != "1":
				v = ""
			}
			c.Fields[fd.Key] = v
		}
	}
	for _, k := range r.PostForm["kinds"] {
		c.Kinds[k] = true
	}
	keep := func(now, was string) string {
		if now == "" {
			return was
		}
		return now
	}
	note := ""
	switch c.Kind {
	case core.ConnWebhook, core.ConnApprise:
		c.URL, c.Username = keep(f("url"), old.URL), f("username")
		if c.Password = r.PostForm.Get("password"); c.Password == "" && c.Username != "" {
			c.Password = old.Password // an empty user name clears both
		}
		if u, err := url.Parse(c.URL); err == nil && u.User != nil {
			s.flash(w, r, back, "Not saved: put the user name and password in their own boxes, not in the address.")
			return
		}
		if c.Kind == core.ConnWebhook {
			c.Method = f("method")
			for _, line := range strings.Split(r.PostForm.Get("headers"), "\n") {
				if line = strings.TrimSpace(line); line == "" {
					continue
				}
				name, value, _ := strings.Cut(line, ":")
				name, value = strings.TrimSpace(name), strings.TrimSpace(value)
				if value == headerKept {
					for _, h := range old.Headers {
						if h[0] == name {
							value = h[1]
						}
					}
				}
				c.Headers = append(c.Headers, [2]string{name, value})
			}
			break
		}
		c.ConfigKey, c.Stateless, c.Type, c.Tags = f("config_key"), f("stateless"), f("type"), f("tags")
		if c.ConfigKey == "" {
			c.Stateless = keep(c.Stateless, old.Stateless)
		}
	case core.ConnTelegram:
		c.BotToken, c.ChatID, c.Silent, c.AppName = keep(f("bot_token"), old.BotToken), f("chat_id"), f("silent") == "1", f("app_name") == "1"
		if t := f("topic_id"); t != "" {
			n, err := strconv.Atoi(t)
			if err != nil {
				n = 1 // refused below, with the reason
			}
			c.TopicID = n
		}
		if c.ChatID == "" && c.On {
			tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			id, name, err := s.eng.TelegramChat(tctx, c.BotToken)
			cancel()
			if err != nil {
				s.flash(w, r, back, "Not saved: "+err.Error()+".")
				return
			}
			c.ChatID, note = id, " It posts to "+name+"."
		}
	}
	if old.ID == "" && !c.On && c.Kind != core.ConnHere && c.Check() != nil {
		s.flash(w, r, "/notifications#add", "Nothing was added, because it is switched off.")
		return
	}
	c, err := s.eng.SaveConnection(ctx, c)
	if err != nil {
		s.flash(w, r, back, "Not saved: "+err.Error()+".")
		return
	}
	s.log.Info("notification connection saved", "kind", c.Kind, "name", c.Name)
	if !c.On && c.Kind != core.ConnHere {
		note = " It is off. You can find it again under Add connection."
	} else if old.ID == "" && c.Kind != core.ConnHere {
		note += " Press Test to check it."
	}
	s.flash(w, r, back, "Saved "+c.Name+"."+note)
}

func (s *Server) notifyConnTest(w http.ResponseWriter, r *http.Request) {
	back := "/notifications#" + r.FormValue("section")
	if err := s.eng.TestNotifyConnection(r.Context(), r.FormValue("id")); err != nil {
		s.flash(w, r, back, "Not sent: "+err.Error()+".")
		return
	}
	msg := "Sent. Check that it arrived."
	if s.eng.TestsAsSonarr(r.Context(), r.FormValue("id")) {
		msg = "Sent. It arrives as a Sonarr test. Add a Discord channel ID to get everything else too."
	}
	s.flash(w, r, back, msg)
}

func (s *Server) notifyConnRemove(w http.ResponseWriter, r *http.Request) {
	if err := s.eng.RemoveConnection(r.Context(), r.FormValue("id")); err != nil {
		s.fail(w, err)
		return
	}
	s.flash(w, r, "/notifications#"+r.FormValue("section"), "Removed.")
}
