package core

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The rest of Sonarr's connections. Each is its fields and what it sends; the
// page, the checks and the queue are the same for all of them.

// ConnField is one box on a service's form.
type ConnField struct {
	Key, Label, Help string
	Type             string // "" text, secret, number, check, select, list (split at commas)
	Default          string
	Options          [][2]string // value and label, for a select
	Need             bool
}

// ConnService is one kind of connection.
type ConnService struct {
	Kind, Label, About, Link string
	Fields                   []ConnField
	// Library services act on files Sonarr, Radarr or Whisparr changed, and
	// have nothing to do for any other notice.
	Library bool
	Warn    string // asked before it is saved switched on
	check   func(c NotifyConnection) error
	send    func(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error
}

// connMessage is a notice as a service gets it.
type connMessage struct {
	n                 Notice
	title, text, link string
	file              *fileChange
}

// full is the text with the link under it.
func (m connMessage) full() string {
	t := m.text
	if m.link != "" {
		t = strings.TrimSpace(t + "\n" + m.link)
	}
	return firstNonEmpty(t, m.title)
}

func (c NotifyConnection) f(key string) string { return c.Fields[key] }
func (c NotifyConnection) on(key string) bool  { return c.Fields[key] == "1" }
func (c NotifyConnection) num(key string) int  { n, _ := strconv.Atoi(c.Fields[key]); return n }
func (c NotifyConnection) list(key string) []string {
	var out []string
	for _, v := range strings.FieldsFunc(c.Fields[key], func(r rune) bool { return r == ',' || r == '\n' }) {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func levels(from int, names ...string) [][2]string {
	var out [][2]string
	for i, n := range names {
		out = append(out, [2]string{strconv.Itoa(from + i), n})
	}
	return out
}

// serverFields is a host as Sonarr asks for it.
func serverFields(port, base string) []ConnField {
	f := []ConnField{{Key: "host", Label: "Host", Help: "A name or IP address, like localhost.", Need: true}, {Key: "port", Label: "Port", Type: "number", Default: port}, {Key: "ssl", Label: "Use SSL (https)", Type: "check"}}
	if base != "-" {
		f = append(f, ConnField{Key: "base", Label: "URL base", Help: "Only behind a proxy with a path.", Default: base})
	}
	return f
}

func (c NotifyConnection) server() string {
	s := "http://"
	if c.on("ssl") {
		s = "https://"
	}
	base := strings.Trim(c.f("base"), "/")
	if base != "" {
		base = "/" + base
	}
	return s + c.f("host") + ":" + c.f("port") + base
}

var mapFields = []ConnField{
	{Key: "map_from", Label: "Map paths from", Help: "Only if it sees your files under another folder: the start of the path Sonarr or Radarr uses."},
	{Key: "map_to", Label: "Map paths to", Help: "What that folder is called there."},
}

func (c NotifyConnection) mapped(path string) string {
	from, to := strings.TrimRight(c.f("map_from"), `/\`), strings.TrimRight(c.f("map_to"), `/\`)
	if rest, ok := strings.CutPrefix(path, from); from != "" && ok && (rest == "" || strings.ContainsAny(rest[:1], `/\`)) {
		return to + rest
	}
	return path
}

var emailList = func(c NotifyConnection, keys ...string) error {
	for _, k := range keys {
		for _, a := range c.list(k) {
			if _, err := mail.ParseAddress(a); err != nil {
				return errors.New("\"" + a + "\" isn't an email address")
			}
		}
	}
	return nil
}

// ConnServices are in the order Sonarr lists them. The four with forms of
// their own (see NotifyConnection) are not here.
var ConnServices = []ConnService{
	{Kind: "script", Label: "Custom Script", About: "Runs a program of yours. Put it in the scripts folder inside BackTrackarr's data folder and make it executable. It gets the notice in BackTrackarr_EventType, BackTrackarr_Title, BackTrackarr_Message, BackTrackarr_From and BackTrackarr_Link, and as JSON on its standard input. The Docker image has no shell or Python, so there it must be a self-contained program.",
		Fields: []ConnField{{Key: "file", Label: "File name", Help: "Just the name, inside the scripts folder.", Need: true}}, check: func(c NotifyConnection) error {
			if !scriptName.MatchString(c.f("file")) {
				return errors.New("give only the script's file name, without a folder")
			}
			return nil
		}, send: sendScript},
	{Kind: "email", Label: "Email", About: "Sends an email through your own mail server or provider.", Fields: []ConnField{
		{Key: "server", Label: "Server", Help: "Like smtp.example.com.", Need: true}, {Key: "port", Label: "Port", Type: "number", Default: "587"},
		{Key: "encryption", Label: "Use encryption", Type: "select", Default: "0", Options: levels(0, "When the server offers it", "Always", "Never")},
		{Key: "username", Label: "User name"}, {Key: "password", Label: "Password", Type: "secret"}, {Key: "from", Label: "From address", Need: true},
		{Key: "to", Label: "To", Type: "list", Help: "Separate several with commas."}, {Key: "cc", Label: "CC", Type: "list"}, {Key: "bcc", Label: "BCC", Type: "list"}},
		check: func(c NotifyConnection) error {
			if len(c.list("to"))+len(c.list("cc"))+len(c.list("bcc")) == 0 {
				return errors.New("fill in at least one address to send to")
			}
			return emailList(c, "from", "to", "cc", "bcc")
		}, send: sendEmail},
	{Kind: "emby", Label: "Emby / Jellyfin", About: "Tells Emby or Jellyfin about files Sonarr, Radarr or Whisparr added or removed, and can show notices in Emby.", Fields: append(append(serverFields("8096", ""),
		ConnField{Key: "key", Label: "API key", Type: "secret", Need: true},
		ConnField{Key: "notify", Label: "Send notifications", Help: "Emby only: Jellyfin no longer takes them.", Type: "check"},
		ConnField{Key: "update", Label: "Update library", Type: "check", Default: "1"}), mapFields...), check: eitherOf("notify", "update"), send: sendEmby},
	{Kind: "gotify", Label: "Gotify", About: "Pushes to your own Gotify server.", Link: "https://gotify.net", Fields: []ConnField{
		{Key: "server", Label: "Server", Help: "Like http://localhost:8070.", Need: true}, {Key: "token", Label: "App token", Type: "secret", Need: true},
		{Key: "priority", Label: "Priority", Type: "select", Default: "5", Options: [][2]string{{"0", "Min"}, {"2", "Low"}, {"5", "Normal"}, {"8", "High"}}}}, check: webServer, send: sendGotify},
	{Kind: "join", Label: "Join", About: "Pushes to your devices with Join.", Link: "https://joaoapps.com/join/", Fields: []ConnField{
		{Key: "key", Label: "API key", Type: "secret", Need: true}, {Key: "devices", Label: "Device names", Type: "list", Help: "Empty means all of them."},
		{Key: "priority", Label: "Priority", Type: "select", Default: "0", Options: levels(-2, "Silent", "Quiet", "Normal", "High", "Emergency")}}, send: sendJoin},
	{Kind: "kodi", Label: "Kodi", About: "Shows notices on a Kodi screen, and can scan its library when files change.", Fields: append(serverFields("8080", "/jsonrpc"),
		ConnField{Key: "username", Label: "User name"}, ConnField{Key: "password", Label: "Password", Type: "secret"},
		ConnField{Key: "seconds", Label: "Seconds on screen", Type: "number", Default: "5"}, ConnField{Key: "notify", Label: "Show notices on screen", Type: "check", Default: "1"},
		ConnField{Key: "update", Label: "Update library", Type: "check"}, ConnField{Key: "clean", Label: "Clean library", Help: "Removes entries whose files are gone.", Type: "check"},
		ConnField{Key: "always", Label: "Update even while a video plays", Type: "check"}), check: func(c NotifyConnection) error {
		if c.num("seconds") < 2 {
			return errors.New("notices have to stay on screen for at least 2 seconds")
		}
		return eitherOf("notify", "update", "clean")(c)
	}, send: sendKodi},
	{Kind: "mailgun", Label: "Mailgun", About: "Sends an email through Mailgun.", Link: "https://www.mailgun.com", Fields: []ConnField{
		{Key: "key", Label: "API key", Type: "secret", Need: true}, {Key: "eu", Label: "Use the EU servers", Type: "check"}, {Key: "from", Label: "From address", Need: true},
		{Key: "domain", Label: "Sender domain", Need: true}, {Key: "to", Label: "Recipients", Type: "list", Help: "Separate several with commas.", Need: true}},
		check: func(c NotifyConnection) error { return emailList(c, "from", "to") }, send: sendMailgun},
	{Kind: "notifiarr", Label: "Notifiarr", About: "Passes *arr events to Notifiarr as those apps do. Other notices go through its Passthrough integration, which needs a Discord channel ID.", Link: "https://notifiarr.com", Fields: []ConnField{
		{Key: "key", Label: "API key", Type: "secret", Need: true}, {Key: "channel", Label: "Discord channel ID", Help: "For notices from anything but the *arr apps. Empty leaves those out."}}, send: sendNotifiarr},
	{Kind: "ntfy", Label: "ntfy.sh", About: "Pushes to ntfy.sh or your own ntfy server.", Link: "https://ntfy.sh", Fields: []ConnField{
		{Key: "server", Label: "Server URL", Help: "Empty means https://ntfy.sh."}, {Key: "token", Label: "Access token", Help: "Used instead of a user name and password.", Type: "secret"},
		{Key: "username", Label: "User name"}, {Key: "password", Label: "Password", Type: "secret"},
		{Key: "priority", Label: "Priority", Type: "select", Default: "3", Options: levels(1, "Min", "Low", "Default", "High", "Max")},
		{Key: "topics", Label: "Topics", Type: "list", Help: "Separate several with commas.", Need: true}, {Key: "tags", Label: "Tags and emojis", Type: "list"}, {Key: "click", Label: "Click URL", Help: "Empty opens what the notice is about."}},
		check: func(c NotifyConnection) error {
			for _, t := range c.list("topics") {
				if !ntfyTopic.MatchString(t) {
					return errors.New("a topic can only have letters, numbers, _ and -")
				}
			}
			if c.f("server") == "" {
				return nil
			}
			return webServer(c)
		}, send: sendNtfy},
	{Kind: "plex", Label: "Plex Media Server", Library: true, About: "Asks Plex to scan the folder of a show or film when Sonarr, Radarr or Whisparr adds, renames or deletes its files. It uses the Plex server BackTrackarr is already connected to. It never changes watch history, ratings or anything else in Plex.",
		Warn: "Plex will scan a show's or film's folder each time its files change. If Plex empties its trash after scans, titles whose files are gone leave the library. Switch it on?", Fields: mapFields, send: sendPlexScan},
	{Kind: "prowl", Label: "Prowl", About: "Pushes to iPhone and iPad with Prowl.", Link: "https://www.prowlapp.com", Fields: []ConnField{{Key: "key", Label: "API key", Type: "secret", Need: true},
		{Key: "priority", Label: "Priority", Type: "select", Default: "0", Options: levels(-2, "Very low", "Low", "Normal", "High", "Emergency")}}, send: sendProwl},
	{Kind: "pushbullet", Label: "Pushbullet", About: "Pushes to your devices or a channel.", Link: "https://www.pushbullet.com", Fields: []ConnField{{Key: "key", Label: "Access token", Type: "secret", Need: true},
		{Key: "devices", Label: "Device IDs", Type: "list", Help: "Empty means all of them."}, {Key: "channels", Label: "Channel tags", Type: "list", Help: "Used instead of devices."}, {Key: "sender", Label: "Sender ID"}}, send: sendPushbullet},
	{Kind: "pushcut", Label: "Pushcut", About: "Pushes to iPhone and iPad with Pushcut.", Link: "https://www.pushcut.io", Fields: []ConnField{{Key: "name", Label: "Notification name", Help: "As it is called in the app.", Need: true},
		{Key: "key", Label: "API key", Type: "secret", Need: true}, {Key: "urgent", Label: "Time sensitive", Type: "check"}}, send: sendPushcut},
	{Kind: "pushover", Label: "Pushover", About: "Pushes to phones and desktops with Pushover.", Link: "https://pushover.net", Fields: []ConnField{{Key: "key", Label: "API key", Type: "secret", Need: true}, {Key: "user", Label: "User key", Type: "secret", Need: true},
		{Key: "devices", Label: "Devices", Type: "list", Help: "Empty means all of them."}, {Key: "priority", Label: "Priority", Type: "select", Default: "0", Options: levels(-2, "Silent", "Quiet", "Normal", "High", "Emergency")},
		{Key: "retry", Label: "Retry", Help: "Emergency only: seconds between repeats, at least 30.", Type: "number", Default: "60"}, {Key: "expire", Label: "Expire", Help: "Emergency only: seconds until it stops, at most 86400.", Type: "number", Default: "3600"},
		{Key: "ttl", Label: "Time to live", Help: "Seconds until it is removed. 0 keeps it.", Type: "number", Default: "0"}, {Key: "sound", Label: "Sound"},
		{Key: "encryption", Label: "Encryption key", Help: "64 hex characters, for end-to-end encryption.", Type: "secret"}}, check: func(c NotifyConnection) error {
		if c.f("priority") == "2" && (c.num("retry") < 30 || c.num("expire") < 1 || c.num("expire") > 86400) {
			return errors.New("emergency priority needs a retry of 30 seconds or more, and an expire of up to 86400")
		}
		if k, err := hex.DecodeString(c.f("encryption")); err != nil || len(k) != 0 && len(k) != 32 {
			return errors.New("the encryption key is 64 characters, 0-9 and a-f")
		}
		return nil
	}, send: sendPushover},
	{Kind: "sendgrid", Label: "SendGrid", About: "Sends an email through SendGrid.", Link: "https://sendgrid.com", Fields: []ConnField{{Key: "server", Label: "Base URL", Default: "https://api.sendgrid.com/v3/", Need: true}, {Key: "key", Label: "API key", Type: "secret", Need: true},
		{Key: "from", Label: "From address", Need: true}, {Key: "to", Label: "Recipients", Type: "list", Help: "Separate several with commas.", Need: true}}, check: func(c NotifyConnection) error {
		if err := webServer(c); err != nil {
			return err
		}
		return emailList(c, "from", "to")
	}, send: sendSendGrid},
	{Kind: "signal", Label: "Signal", About: "Sends through your own signal-cli-rest-api server.", Link: "https://github.com/bbernhard/signal-cli-rest-api", Fields: append(serverFields("8080", "-"),
		ConnField{Key: "sender", Label: "Sender number", Help: "The number registered with that server, like +15550100.", Need: true}, ConnField{Key: "to", Label: "Group ID or phone number", Need: true},
		ConnField{Key: "username", Label: "User name"}, ConnField{Key: "password", Label: "Password", Type: "secret"}), send: sendSignal},
	{Kind: "simplepush", Label: "Simplepush", About: "Pushes to Android with Simplepush.", Link: "https://simplepush.io", Fields: []ConnField{{Key: "key", Label: "Key", Type: "secret", Need: true}, {Key: "event", Label: "Event", Help: "Changes how the push looks and sounds."}}, send: sendSimplepush},
	{Kind: "slack", Label: "Slack", About: "Posts to a Slack channel through an incoming webhook.", Link: "https://api.slack.com/messaging/webhooks", Fields: []ConnField{{Key: "server", Label: "Webhook URL", Type: "secret", Need: true}, {Key: "username", Label: "User name", Default: "BackTrackarr"},
		{Key: "icon", Label: "Icon", Help: "An emoji like :tv:, or a picture's address."}, {Key: "channel", Label: "Channel", Help: "Empty uses the webhook's own, like #other-channel."}}, check: webServer, send: sendSlack},
	{Kind: "synology", Label: "Synology Indexer", Library: true, About: "Tells a Synology NAS which files changed. It runs Synology's own synoindex, so it only works when BackTrackarr itself runs on the NAS without Docker.", Fields: []ConnField{{Key: "update", Label: "Update library", Type: "check", Default: "1"}}, send: sendSynology},
	{Kind: "trakt", Label: "Trakt", Library: true, About: "Keeps your Trakt collection in step with the files Sonarr and Radarr add and delete. It uses the Trakt account BackTrackarr is connected to on Connections.",
		Warn: "This adds to and removes from the collection on your Trakt account. Switch it on?", send: sendTrakt},
	{Kind: "twitter", Label: "Twitter", About: "Posts to X, once called Twitter, or sends a direct message. It needs your own developer app there, which may cost money.", Link: "https://developer.x.com", Fields: []ConnField{
		{Key: "consumer_key", Label: "Consumer key", Type: "secret", Need: true}, {Key: "consumer_secret", Label: "Consumer secret", Type: "secret", Need: true},
		{Key: "token", Label: "Access token", Type: "secret", Need: true}, {Key: "token_secret", Label: "Access token secret", Type: "secret", Need: true},
		{Key: "mention", Label: "Mention", Help: "A user name to mention, or to message."}, {Key: "dm", Label: "Send a direct message instead of a public post", Type: "check", Default: "1"}},
		check: func(c NotifyConnection) error {
			if m := strings.TrimPrefix(c.f("mention"), "@"); c.on("dm") && m == "" || m != "" && !xName.MatchString(m) {
				return errors.New("fill in the user name to mention or message")
			}
			return nil
		}, send: sendTwitter},
}

var (
	ntfyTopic  = regexp.MustCompile(`^[\w-]{1,64}$`)
	xName      = regexp.MustCompile(`^\w{1,15}$`)
	scriptName = regexp.MustCompile(`^[\w][\w. -]*$`)
)

func connService(kind string) *ConnService {
	for i := range ConnServices {
		if ConnServices[i].Kind == kind {
			return &ConnServices[i]
		}
	}
	return nil
}

func eitherOf(keys ...string) func(NotifyConnection) error {
	return func(c NotifyConnection) error {
		if slices.ContainsFunc(keys, c.on) {
			return nil
		}
		return errors.New("tick at least one thing for it to do")
	}
}

func webServer(c NotifyConnection) error {
	if u, err := url.Parse(c.f("server")); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("the address should start with http:// or https://")
	}
	return nil
}

// Check says what is wrong with a service's settings.
func (s *ConnService) Check(c NotifyConnection) error {
	for _, f := range s.Fields {
		v := c.f(f.Key)
		if f.Need && strings.TrimSpace(v) == "" {
			return errors.New("fill in " + f.Label)
		}
		if n, err := strconv.Atoi(v); f.Type == "number" && (err != nil || n < 0 || f.Key == "port" && (n < 1 || n > 65535)) {
			return errors.New(f.Label + " should be a number")
		}
		if f.Type == "select" && !slices.ContainsFunc(f.Options, func(o [2]string) bool { return o[0] == v }) {
			return errors.New("choose one for " + f.Label)
		}
	}
	if h := c.f("host"); strings.ContainsAny(h, "/@ ?#") {
		return errors.New("the host is only a name or IP address, without http:// or a path")
	}
	if s.check != nil {
		return s.check(c)
	}
	return nil
}

func (e *Engine) message(n Notice) connMessage {
	return connMessage{n: n, title: cut(n.Title, 250), text: noticeText(n), link: e.noticeLink(n), file: readFileChange(n.raw)}
}

// ask makes one request. h are extra headers; "user:password" goes in basic.
type ask struct {
	method, url, basic string
	h                  map[string]string
	json               any
	form               url.Values
}

func (e *Engine) ask(ctx context.Context, who string, a ask) (int, []byte, error) {
	var body io.Reader
	kind := ""
	switch {
	case a.json != nil:
		b, err := json.Marshal(a.json)
		if err != nil {
			return 0, nil, err
		}
		body, kind = bytes.NewReader(b), "application/json"
	case a.form != nil:
		body, kind = strings.NewReader(a.form.Encode()), "application/x-www-form-urlencoded"
	}
	if a.method == "" {
		a.method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, a.method, a.url, body)
	if err != nil {
		return 0, nil, errors.New("the address isn't valid") // the address can hold a secret
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "BackTrackarr")
	if user, pass, ok := strings.Cut(a.basic, ":"); ok && a.basic != ":" {
		req.SetBasicAuth(user, pass)
	}
	for k, v := range a.h {
		req.Header.Set(k, v)
	}
	client := http.Client{Timeout: 15 * time.Second, Transport: e.notes.httpClient().Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, answerError(who, 0, "", errTryLater)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, msg, answerError(who, resp.StatusCode, saidWhy(msg), nil)
}

// saidWhy finds the reason in a service's answer.
func saidWhy(msg []byte) string {
	var m map[string]any
	if json.Unmarshal(msg, &m) != nil {
		return ""
	}
	for _, k := range []string{"error", "errorDescription", "message", "errors", "detail"} {
		switch v := m[k].(type) {
		case string:
			return v
		case map[string]any:
			if s, ok := v["message"].(string); ok {
				return s
			}
		case []any:
			if len(v) > 0 {
				if s, ok := v[0].(string); ok {
					return s
				}
				if o, ok := v[0].(map[string]any); ok {
					if s, ok := o["message"].(string); ok {
						return s
					}
				}
			}
		}
	}
	return ""
}

func (e *Engine) tell(ctx context.Context, who string, a ask) error {
	_, _, err := e.ask(ctx, who, a)
	return err
}

// connAPI holds the services' own addresses; tests point them at a stand-in.
var connAPI = map[string]string{
	"join": "https://joinjoaomgcd.appspot.com", "mailgun": "https://api.mailgun.net", "mailgun_eu": "https://api.eu.mailgun.net", "notifiarr": "https://notifiarr.com",
	"prowl": "https://api.prowlapp.com", "pushbullet": "https://api.pushbullet.com", "pushcut": "https://api.pushcut.io", "pushover": "https://api.pushover.net",
	"simplepush": "https://api.simplepush.io", "twitter": "https://api.twitter.com",
}

func sendGotify(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	body := map[string]any{"title": m.title, "message": m.full(), "priority": c.num("priority")}
	if m.link != "" {
		body["extras"] = map[string]any{"client::notification": map[string]any{"click": map[string]string{"url": m.link}}}
	}
	return e.tell(ctx, "Gotify", ask{url: strings.TrimRight(c.f("server"), "/") + "/message?token=" + url.QueryEscape(c.f("token")), json: body})
}

func sendJoin(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	q := url.Values{"apikey": {c.f("key")}, "title": {m.title}, "text": {cut(firstNonEmpty(m.text, m.title), 1000)}, "priority": {c.f("priority")}}
	if d := c.list("devices"); len(d) > 0 {
		q.Set("deviceNames", strings.Join(d, ","))
	} else {
		q.Set("deviceId", "group.all")
	}
	if m.link != "" {
		q.Set("url", m.link)
	}
	_, msg, err := e.ask(ctx, "Join", ask{method: http.MethodGet, url: connAPI["join"] + "/_ah/api/messaging/v1/sendPush?" + q.Encode()})
	var said struct {
		Success       bool
		UserAuthError bool
		ErrorMessage  string
	}
	if err != nil || json.Unmarshal(msg, &said) != nil || said.Success {
		return err
	}
	if said.UserAuthError || said.ErrorMessage == "No device to send message to" {
		return errors.New("Join didn't accept the API key")
	}
	return errors.New("Join says: " + firstNonEmpty(said.ErrorMessage, "it couldn't be sent"))
}

func sendMailgun(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	at := connAPI["mailgun"]
	if c.on("eu") {
		at = connAPI["mailgun_eu"]
	}
	return e.tell(ctx, "Mailgun", ask{url: at + "/v3/" + url.PathEscape(c.f("domain")) + "/messages", basic: "api:" + c.f("key"),
		form: url.Values{"from": {c.f("from")}, "to": c.list("to"), "subject": {m.title}, "text": {m.full()}}})
}

func sendSendGrid(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	var to []map[string]string
	for _, a := range c.list("to") {
		to = append(to, map[string]string{"email": a})
	}
	return e.tell(ctx, "SendGrid", ask{url: strings.TrimRight(c.f("server"), "/") + "/mail/send", h: map[string]string{"Authorization": "Bearer " + c.f("key")}, json: map[string]any{
		"from": map[string]string{"email": c.f("from")}, "personalizations": []any{map[string]any{"subject": m.title, "to": to}}, "content": []any{map[string]string{"type": "text/plain", "value": m.full()}}}})
}

func sendNtfy(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	q := url.Values{"title": {m.title}, "message": {cut(firstNonEmpty(m.text, m.title), 1200)}, "priority": {c.f("priority")}}
	if t := c.list("tags"); len(t) > 0 {
		q.Set("tags", strings.Join(t, ","))
	}
	if click := firstNonEmpty(c.f("click"), m.link); click != "" {
		q.Set("click", click)
	}
	a := ask{basic: c.f("username") + ":" + c.f("password")}
	if t := c.f("token"); t != "" {
		a.basic, a.h = "", map[string]string{"Authorization": "Bearer " + t}
	}
	return each(c.list("topics"), func(t string) error {
		a.url = strings.TrimRight(firstNonEmpty(c.f("server"), "https://ntfy.sh"), "/") + "/" + t + "?" + q.Encode()
		return e.tell(ctx, "ntfy", a)
	})
}

// each sends to every one, and reports the first that failed. When some
// worked it isn't tried again, or those would get it twice.
func each(to []string, send func(string) error) error {
	var first error
	worked := false
	for _, t := range to {
		if err := send(t); err == nil {
			worked = true
		} else if first == nil {
			first = err
		}
	}
	if first != nil && worked {
		return errors.New("some got it, but " + strings.TrimSuffix(first.Error(), ": "+errTryLater.Error()))
	}
	return first
}

func sendProwl(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	f := url.Values{"apikey": {c.f("key")}, "application": {"BackTrackarr"}, "event": {m.title}, "description": {firstNonEmpty(m.text, m.title)}, "priority": {c.f("priority")}}
	if m.link != "" {
		f.Set("url", m.link)
	}
	return e.tell(ctx, "Prowl", ask{url: connAPI["prowl"] + "/publicapi/add", form: f})
}

func sendPushbullet(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	push := func(key, to string) error {
		f := url.Values{"type": {"note"}, "title": {m.title}, "body": {m.full()}}
		if s := c.f("sender"); s != "" {
			f.Set("source_device_iden", s)
		}
		if key != "" {
			f.Set(key, to)
		}
		return e.tell(ctx, "Pushbullet", ask{url: connAPI["pushbullet"] + "/v2/pushes", basic: c.f("key") + ":", form: f})
	}
	if t := c.list("channels"); len(t) > 0 {
		return each(t, func(t string) error { return push("channel_tag", t) })
	}
	if d := c.list("devices"); len(d) > 0 {
		return each(d, func(d string) error {
			if _, err := strconv.ParseInt(d, 10, 64); err == nil {
				return push("device_id", d)
			}
			return push("device_iden", d)
		})
	}
	return push("", "")
}

func sendPushcut(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	body := map[string]any{"title": m.title, "text": firstNonEmpty(m.text, m.title), "isTimeSensitive": c.on("urgent")}
	if m.link != "" {
		body["actions"] = []any{map[string]string{"name": "Open", "url": m.link}}
	}
	return e.tell(ctx, "Pushcut", ask{url: connAPI["pushcut"] + "/v1/notifications/" + url.PathEscape(c.f("name")), h: map[string]string{"API-Key": c.f("key")}, json: body})
}

func sendPushover(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	title, text := m.title, cut(firstNonEmpty(m.text, m.title), 1000)
	f := url.Values{"token": {c.f("key")}, "user": {c.f("user")}, "device": {strings.Join(c.list("devices"), ",")}, "priority": {c.f("priority")}}
	if key, _ := hex.DecodeString(c.f("encryption")); len(key) == 32 {
		title, text = pushoverSeal(title, key), pushoverSeal(text, key)
		f.Set("encrypted", "1")
	} else if m.link != "" {
		f.Set("url", cut(m.link, 500))
	}
	f.Set("title", title)
	f.Set("message", text)
	if c.f("priority") == "2" {
		f.Set("retry", c.f("retry"))
		f.Set("expire", c.f("expire"))
	}
	if c.num("ttl") > 0 {
		f.Set("ttl", c.f("ttl"))
	}
	if s := c.f("sound"); s != "" {
		f.Set("sound", s)
	}
	return e.tell(ctx, "Pushover", ask{url: connAPI["pushover"] + "/1/messages.json", form: f})
}

// pushoverSeal is Pushover's end-to-end encryption: gzip, AES-256-CBC, then
// an HMAC over the start value and the text.
func pushoverSeal(s string, key []byte) string {
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	_, _ = w.Write([]byte(s))
	_ = w.Close()
	pad := aes.BlockSize - z.Len()%aes.BlockSize
	z.Write(bytes.Repeat([]byte{byte(pad)}, pad))
	out := make([]byte, aes.BlockSize+z.Len())
	_, _ = rand.Read(out[:aes.BlockSize])
	block, _ := aes.NewCipher(key) // 32 bytes, checked by the caller
	cipher.NewCBCEncrypter(block, out[:aes.BlockSize]).CryptBlocks(out[aes.BlockSize:], z.Bytes())
	mac := hmac.New(sha256.New, key)
	mac.Write(out)
	return base64.StdEncoding.EncodeToString(mac.Sum(out))
}

func sendSignal(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	return e.tell(ctx, "Signal", ask{url: c.server() + "/v2/send", basic: c.f("username") + ":" + c.f("password"),
		json: map[string]any{"message": m.title + "\n" + m.full(), "number": c.f("sender"), "recipients": []string{c.f("to")}}})
}

func sendSimplepush(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	return e.tell(ctx, "Simplepush", ask{url: connAPI["simplepush"] + "/send", form: url.Values{"key": {c.f("key")}, "event": {c.f("event")}, "title": {m.title}, "msg": {m.full()}}})
}

var slackEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func sendSlack(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	card := map[string]any{"fallback": slackEscape.Replace(m.title), "title": slackEscape.Replace(m.title), "text": slackEscape.Replace(m.text), "color": fmt.Sprintf("#%06x", noticeColor(m.n))}
	if m.link != "" {
		card["title_link"] = m.link
	}
	body := map[string]any{"username": firstNonEmpty(c.f("username"), "BackTrackarr"), "attachments": []any{card}}
	if i := c.f("icon"); strings.HasPrefix(i, "http") {
		body["icon_url"] = i
	} else if i != "" {
		body["icon_emoji"] = i
	}
	if ch := c.f("channel"); ch != "" {
		body["channel"] = ch
	}
	return e.tell(ctx, "Slack", ask{url: c.f("server"), json: body})
}

// sendNotifiarr posts *arr events where those apps would, and anything else to
// its Passthrough integration.
func sendNotifiarr(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	app, body := "", any(nil)
	var raw map[string]any
	if json.Unmarshal(m.n.raw, &raw) == nil {
		for _, k := range [][2]string{{"series", "sonarr"}, {"movie", "radarr"}, {"artist", "lidarr"}, {"author", "readarr"}} {
			if raw[k[0]] != nil {
				app, body = k[1], raw
			}
		}
	}
	h := map[string]string{"X-API-Key": c.f("key")}
	if m.n.Event == "Test" {
		app, body = "sonarr", map[string]any{"eventType": "Test", "instanceName": "BackTrackarr", "series": map[string]any{"id": 1, "title": "Test Title", "path": "C:\\testpath", "tvdbId": 1234}, "episodes": []any{map[string]any{"id": 123, "episodeNumber": 1, "seasonNumber": 1, "title": "Test title"}}}
	}
	if app != "" {
		return e.tell(ctx, "Notifiarr", ask{url: connAPI["notifiarr"] + "/api/v1/notification/" + app, h: h, json: body})
	}
	ch, err := strconv.ParseInt(c.f("channel"), 10, 64)
	if err != nil {
		return errors.New("Notifiarr needs a Discord channel ID for this kind of notice")
	}
	return e.tell(ctx, "Notifiarr", ask{url: connAPI["notifiarr"] + "/api/v1/notification/passthrough", h: h, json: map[string]any{
		"notification": map[string]any{"update": false, "name": "BackTrackarr", "event": ""},
		"discord":      map[string]any{"color": fmt.Sprintf("%06X", noticeColor(m.n)), "text": map[string]any{"title": m.title, "description": m.full()}, "ids": map[string]any{"channel": ch}}}})
}

// sendTwitter posts, or messages one person, signed with OAuth 1.0a. The
// 1.1 addresses Sonarr uses are closed to new apps, so these are X's v2.
func sendTwitter(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	call := func(method, path string, body any) ([]byte, error) {
		at := connAPI["twitter"] + path
		_, msg, err := e.ask(ctx, "X", ask{method: method, url: at, json: body, h: map[string]string{"Authorization": oauth1(method, at, c, strconv.FormatInt(time.Now().Unix(), 10), newNotifyID()+newNotifyID())}})
		return msg, err
	}
	who := strings.TrimPrefix(c.f("mention"), "@")
	text := m.title
	if m.text != "" {
		text += "\n" + m.text
	}
	if !c.on("dm") {
		if who != "" {
			who = " @" + who
		}
		_, err := call(http.MethodPost, "/2/tweets", map[string]string{"text": cut(text, 275-len(who)) + who})
		return err
	}
	msg, err := call(http.MethodGet, "/2/users/by/username/"+who, nil)
	if err != nil {
		return err
	}
	var user struct{ Data struct{ ID string } }
	if json.Unmarshal(msg, &user); user.Data.ID == "" {
		return errors.New("X doesn't know the user " + who)
	}
	_, err = call(http.MethodPost, "/2/dm_conversations/with/"+url.PathEscape(user.Data.ID)+"/messages", map[string]string{"text": m.title + "\n" + m.full()})
	return err
}

// oauth1 signs a request with no query; a JSON body isn't part of it.
func oauth1(method, at string, c NotifyConnection, stamp, nonce string) string {
	esc := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	p := [][2]string{{"oauth_consumer_key", c.f("consumer_key")}, {"oauth_nonce", nonce}, {"oauth_signature_method", "HMAC-SHA1"}, {"oauth_timestamp", stamp}, {"oauth_token", c.f("token")}, {"oauth_version", "1.0"}}
	var pairs, out []string
	for _, kv := range p {
		pairs = append(pairs, esc(kv[0])+"="+esc(kv[1]))
		out = append(out, kv[0]+`="`+esc(kv[1])+`"`)
	}
	mac := hmac.New(sha1.New, []byte(esc(c.f("consumer_secret"))+"&"+esc(c.f("token_secret"))))
	mac.Write([]byte(method + "&" + esc(at) + "&" + esc(strings.Join(pairs, "&"))))
	out = append(out, `oauth_signature="`+esc(base64.StdEncoding.EncodeToString(mac.Sum(nil)))+`"`)
	return "OAuth " + strings.Join(out, ", ")
}
