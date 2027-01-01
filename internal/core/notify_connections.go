package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Connections are the other places notices go besides Discord, done the way
// Sonarr and Radarr do theirs: each has its own settings and its own choice of
// what it sends, and gets the same requests theirs would. Discord keeps its
// channels and rules.

const (
	ConnHere     = "backtrackarr" // the notification center and the Android app
	ConnWebhook  = "webhook"
	ConnApprise  = "apprise"
	ConnTelegram = "telegram"

	SendAll  = "all"
	SendPick = "pick"
	// SendUsual is BackTrackarr's own center until someone picks: see usual.
	SendUsual = "usual"
)

// NotifyConnection is one of them.
type NotifyConnection struct {
	ID    string          `json:"id"`
	Kind  string          `json:"kind"`
	Name  string          `json:"name"`
	On    bool            `json:"on"`
	Send  string          `json:"send"`            // SendAll or SendPick
	Kinds map[string]bool `json:"kinds,omitempty"` // the picked ones: "event|watched", "Sonarr|grab"

	URL      string      `json:"url,omitempty"` // the webhook, or the Apprise server; may be a secret
	Method   string      `json:"method,omitempty"`
	Username string      `json:"username,omitempty"`
	Password string      `json:"password,omitempty"`
	Headers  [][2]string `json:"headers,omitempty"`

	ConfigKey string `json:"config_key,omitempty"` // Apprise: a saved configuration, or
	Stateless string `json:"stateless,omitempty"`  // the addresses themselves, which hold secrets
	Type      string `json:"type,omitempty"`       // info, success, warning, failure; "" goes by the notice
	Tags      string `json:"tags,omitempty"`

	BotToken string `json:"bot_token,omitempty"` // Telegram
	ChatID   string `json:"chat_id,omitempty"`
	TopicID  int    `json:"topic_id,omitempty"`
	Silent   bool   `json:"silent,omitempty"`
	AppName  bool   `json:"app_name,omitempty"` // "BackTrackarr - " before the title

	Fields map[string]string `json:"fields,omitempty"` // for the kinds in ConnServices; some are secrets
}

var (
	telegramAPI   = "https://api.telegram.org" // tests point it at a stand-in
	telegramToken = regexp.MustCompile(`^\d+:[\w-]{20,}$`)
	telegramChat  = regexp.MustCompile(`^(-?\d+|@\w{4,})$`)
	appriseKey    = regexp.MustCompile(`^[a-z0-9-]*$`) // as Sonarr allows
)

// Check says what is wrong with its settings.
func (c NotifyConnection) Check() error {
	web := func(what string) error {
		if u, err := url.Parse(c.URL); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
			return errors.New(what + " should be a full address that starts with http:// or https://")
		}
		return nil
	}
	switch c.Kind {
	case ConnHere:
	case ConnWebhook:
		if err := web("the webhook URL"); err != nil {
			return err
		}
		if c.Method != http.MethodPost && c.Method != http.MethodPut {
			return errors.New("the method is POST or PUT")
		}
		for _, h := range c.Headers {
			if h[0] == "" || strings.ContainsAny(h[0], " \t\r\n:") || strings.ContainsAny(h[1], "\r\n") {
				return errors.New("each header is a line like X-Name: value")
			}
		}
	case ConnApprise:
		if err := web("the Apprise server"); err != nil {
			return err
		}
		switch {
		case (c.ConfigKey == "") == (c.Stateless == ""):
			return errors.New("fill in either the configuration key or the stateless URLs, not both")
		case !appriseKey.MatchString(c.ConfigKey):
			return errors.New("the configuration key can only have a-z, 0-9 and -")
		case c.Stateless != "" && c.Tags != "":
			return errors.New("stateless URLs don't support tags")
		case !slices.Contains([]string{"", "info", "success", "warning", "failure"}, c.Type):
			return errors.New("that notification type is unknown")
		}
	case ConnTelegram:
		switch {
		case !telegramToken.MatchString(c.BotToken):
			return errors.New("that isn't a bot token. BotFather gives you one like 123456789:AAE…")
		case !telegramChat.MatchString(c.ChatID):
			return errors.New("the chat ID is a number, or a public channel's @name")
		case c.TopicID < 0 || c.TopicID == 1:
			return errors.New("the topic ID must be greater than 1, or empty")
		}
	default:
		if s := connService(c.Kind); s != nil {
			return s.Check(c)
		}
		return errors.New("that kind of connection is unknown")
	}
	return nil
}

// Label names the service, for messages.
func (c NotifyConnection) Label() string {
	switch c.Kind {
	case ConnApprise:
		return "Apprise"
	case ConnTelegram:
		return "Telegram"
	case ConnHere:
		return "BackTrackarr"
	}
	if s := connService(c.Kind); s != nil {
		return s.Label
	}
	return "The webhook"
}

// kindOff: is this kind switched off under Discord? An app that is off, or
// was never set up, only counts with app.
func kindOff(set NotifySettings, key string, app bool) bool {
	from, id, _ := strings.Cut(key, "|")
	if from == "event" {
		r, saved := set.Rules[id]
		return !r.On && (saved || !notifyOnByDefault[id])
	}
	t, saved := set.Arr[from].Triggers[id]
	return t.Off || !saved && QuietUnlessTicked(from, id) || app && !set.Arr[from].On
}

func (c NotifyConnection) library() bool {
	s := connService(c.Kind)
	return s != nil && s.Library
}

// Sends says whether a kind goes there now, for the ticks on its page.
func (c NotifyConnection) Sends(set NotifySettings, key string) bool {
	c.On = true
	return !set.Muted[key] && c.wants(set, key)
}

func (c NotifyConnection) wants(set NotifySettings, key string) bool {
	if !c.On || key == "" {
		return false
	}
	if c.Send == SendUsual {
		return set.usual(key)
	}
	return c.Send == SendAll || c.Kinds[key]
}

// usualHere are BackTrackarr's own kinds its center shows until someone
// picks: what needs a person, not every play. notifyOnByDefault adds more.
var usualHere = map[string]bool{"backup_failed": true, "delete_failed": true, "alert": true, "job_failed": true,
	"recorded": true, "record_failed": true}

// usual: does the center show this kind before anyone picked? A switch that
// was already set by hand counts.
func (s NotifySettings) usual(key string) bool {
	from, id, _ := strings.Cut(key, "|")
	if from == "event" {
		if r, saved := s.Rules[id]; saved {
			return r.On
		}
		return usualHere[id] || notifyOnByDefault[id]
	}
	if a, saved := s.Arr[from]; saved && !a.On && a.Channel != "" { // a mute alone leaves no channel
		if _, picked := a.Triggers[id]; !picked {
			return false // the whole app was switched off
		}
	}
	return !kindOff(s, key, false)
}

// discordWants: does a kind go to a Discord channel?
func (s NotifySettings) discordWants(key string) bool {
	return len(s.Channels) > 0 && !kindOff(s, key, true)
}

// tidyConnections drops connections of a kind that is gone, and turns the old
// "same as Discord" choice into the ticks it stood for.
func (e *Engine) tidyConnections(ctx context.Context, set *NotifySettings) {
	set.Connections = slices.DeleteFunc(set.Connections, func(c NotifyConnection) bool {
		return c.Kind != ConnHere && c.Kind != ConnWebhook && c.Kind != ConnApprise && c.Kind != ConnTelegram && connService(c.Kind) == nil
	})
	var same map[string]bool
	for i := range set.Connections {
		c := &set.Connections[i]
		if c.Send == SendAll || c.Send == SendPick || c.Kind == ConnHere && c.Send == SendUsual {
			continue
		}
		if same == nil {
			same = map[string]bool{}
			add := func(from string, ids []ArrTriggerInfo) {
				for _, t := range ids {
					if key := from + "|" + t.ID; !kindOff(*set, key, true) {
						same[key] = true
					}
				}
			}
			for _, ev := range NotifyEvents {
				if key := "event|" + ev.ID; !kindOff(*set, key, true) {
					same[key] = true
				}
			}
			for _, in := range e.cfg.Arr {
				add(in.Name, TriggersFor(in.Kind))
			}
			for _, a := range e.AppSenders(ctx) {
				add(a.Key(), a.Triggers)
			}
		}
		c.Send, c.Kinds = SendPick, maps.Clone(same)
	}
	// Notices go to BackTrackarr itself unless that was switched off.
	// It is kept last, so the ones that were added keep their places.
	here := NotifyConnection{ID: ConnHere, Kind: ConnHere, Name: "BackTrackarr", On: true, Send: SendUsual}
	set.Connections = append(slices.DeleteFunc(set.Connections, func(c NotifyConnection) bool {
		if c.Kind == ConnHere {
			here = c
		}
		return c.Kind == ConnHere
	}), here)
	if !set.RecordKinds {
		set.RecordKinds = true
		if c := &set.Connections[len(set.Connections)-1]; c.Send == SendPick {
			c.Kinds = maps.Clone(c.Kinds)
			if c.Kinds == nil {
				c.Kinds = map[string]bool{}
			}
			c.Kinds["event|recorded"], c.Kinds["event|record_failed"] = true, true
		}
	}
}

// connectionsFor lists where else a notice goes. A critical one always goes
// to BackTrackarr itself, unless that is switched off altogether.
func (e *Engine) connectionsFor(set NotifySettings, n Notice) []NotifyConnection {
	out := e.wantedBy(set, n)
	if n.critical && !slices.ContainsFunc(out, func(c NotifyConnection) bool { return c.Kind == ConnHere }) {
		for _, c := range set.Connections {
			if c.Kind == ConnHere && c.On {
				out = append(out, c)
			}
		}
	}
	return out
}

func (e *Engine) wantedBy(set NotifySettings, n Notice) []NotifyConnection {
	key := noticeKind(n)
	if key == "" || key == frontarrKind || n.Event == "noop" || set.Muted[key] { // Frontarr picks its own channel
		return nil
	}
	if ev, ok := strings.CutPrefix(key, "event|"); ok { // "Only for" holds everywhere
		if p := set.Rules[ev].People; len(p) > 0 && n.Person != "" && !inList(p, n.Person) {
			return nil
		}
	}
	var out []NotifyConnection
	for _, c := range set.Connections {
		if c.library() && readFileChange(n.raw) == nil {
			continue // nothing for it to do
		}
		if c.cantTake(n) {
			continue
		}
		if c.wants(set, key) {
			out = append(out, c)
		}
	}
	return out
}

// alsoSend queues a notice for its connections. logID is its line in the
// notification center, 0 when it went nowhere yet.
func (e *Engine) alsoSend(ctx context.Context, n Notice, conns []NotifyConnection, logID int64) {
	for _, c := range conns {
		if n.Dedupe != "" && e.sentLately(c.ID+"|"+n.Event+"|"+n.Dedupe) {
			continue
		}
		n := n
		n.to, n.logID, n.ownLine = c.ID, logID, logID == 0
		if c.library() && logID == 0 {
			// A scan isn't news: it gets no line of its own.
			n.ownLine = false
			e.queueFor(c.ID, n)
			continue
		}
		if logID == 0 {
			logID = e.logNotice(ctx, n, c.Name, "waiting", "")
			n.logID = logID
		} else {
			e.noticeWent(ctx, n, c.Name, "waiting", "")
		}
		if !e.queueFor(c.ID, n) {
			e.noticeWent(ctx, n, c.Name, "not sent", "Too many at once, so this one was dropped")
		}
	}
}

// NoticeAlso is how one more place a notice went to did.
type NoticeAlso struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Why    string `json:"why,omitempty"`
}

// noticeWent notes how a connection did: on the notice's own line when it was
// the first place it went, else beside it.
func (e *Engine) noticeWent(ctx context.Context, n Notice, name, status, why string) {
	if n.to == "" && !n.beside || n.ownLine {
		e.updateNotice(ctx, n.logID, status, why)
		return
	}
	e.notes.logMu.Lock()
	defer e.notes.logMu.Unlock()
	for i := range e.notes.log {
		l := &e.notes.log[i]
		if l.ID != n.logID {
			continue
		}
		also := slices.Clone(l.Also) // others may be reading the old one
		at := slices.IndexFunc(also, func(a NoticeAlso) bool { return a.Name == name })
		if at < 0 {
			at, also = len(also), append(also, NoticeAlso{Name: name})
		}
		also[at].Status, also[at].Why = status, why
		l.Also = also
	}
	e.saveNoticeLog(ctx)
}

func (e *Engine) connection(ctx context.Context, id string) (NotifyConnection, bool) {
	for _, c := range e.NotifySettings(ctx).Connections {
		if c.ID == id {
			return c, true
		}
	}
	return NotifyConnection{}, false
}

// SaveConnection adds a connection, or changes the one with its ID.
func (e *Engine) SaveConnection(ctx context.Context, c NotifyConnection) (NotifyConnection, error) {
	if c.Kind == ConnHere {
		c.ID, c.Name = ConnHere, "BackTrackarr"
	}
	if c.Send != SendAll {
		c.Send = SendPick
	}
	if c.On { // one that is off can be saved half filled in
		if err := c.Check(); err != nil {
			return c, err
		}
	}
	if c.Name == "" {
		c.Name = strings.TrimPrefix(c.Label(), "The ")
	}
	set := e.NotifySettings(ctx)
	for k := range c.Kinds { // picked by hand: that undoes a mute
		if c.Send == SendPick {
			delete(set.Muted, k)
		}
	}
	i := slices.IndexFunc(set.Connections, func(o NotifyConnection) bool { return o.ID == c.ID })
	if c.ID == "" {
		c.ID = newNotifyID()
	} else if i < 0 && c.Kind != ConnHere {
		return c, errors.New("that connection no longer exists")
	}
	if i >= 0 {
		set.Connections[i] = c
	} else {
		set.Connections = append(set.Connections, c)
	}
	return c, e.SetNotifySettings(ctx, set)
}

// RemoveConnection forgets a connection and its secrets.
func (e *Engine) RemoveConnection(ctx context.Context, id string) error {
	set := e.NotifySettings(ctx)
	set.Connections = slices.DeleteFunc(set.Connections, func(c NotifyConnection) bool { return c.ID == id })
	e.setAlert(ctx, "notify|"+id, "")
	return e.SetNotifySettings(ctx, set)
}

// TestNotifyConnection sends a sample to one connection now.
func (e *Engine) TestNotifyConnection(ctx context.Context, id string) error {
	e.notes.init()
	c, ok := e.connection(ctx, id)
	if !ok {
		return errors.New("that connection no longer exists")
	}
	if err := c.Check(); err != nil {
		return err
	}
	n := Notice{Event: "Test", Title: "Test notification", Description: "This is a test message from BackTrackarr.", At: time.Now()}
	return e.sent(ctx, c.ID, c.Name, n, e.sendTo(ctx, c, n))
}

// TestsAsSonarr says a connection's test message looks like one from Sonarr:
// Notifiarr without a channel takes nothing else.
func (e *Engine) TestsAsSonarr(ctx context.Context, id string) bool {
	c, ok := e.connection(ctx, id)
	return ok && c.cantTake(Notice{})
}

func (e *Engine) sendTo(ctx context.Context, c NotifyConnection, n Notice) error {
	switch c.Kind {
	case ConnWebhook:
		return e.sendWebhook(ctx, c, n)
	case ConnApprise:
		return e.sendApprise(ctx, c, n)
	case ConnTelegram:
		return e.sendTelegram(ctx, c, n)
	}
	if s := connService(c.Kind); s != nil {
		return s.send(e, ctx, c, e.message(n))
	}
	return nil
}

// noticeLink is the address a notice opens.
func (e *Engine) noticeLink(n Notice) string {
	switch {
	case n.URL != "" && e.cfg.BaseURL != "":
		return e.cfg.BaseURL + n.URL
	case strings.HasPrefix(n.Link, "https://") || strings.HasPrefix(n.Link, "http://"):
		return n.Link
	case n.logID != 0 && e.cfg.BaseURL != "":
		return e.cfg.BaseURL + "/notices/" + strconv.FormatInt(n.logID, 10)
	}
	return ""
}

// noticeText is a notice as plain text, without its title.
func noticeText(n Notice) string {
	var l []string
	if n.Description != "" {
		l = append(l, cut(strings.ReplaceAll(n.Description, "**", ""), 2500)) // Discord's bold
	}
	for i, f := range n.Fields {
		if f[1] != "" && i < 20 {
			l = append(l, cut(f[0], 80)+": "+cut(f[1], 300))
		}
	}
	return cut(strings.Join(l, "\n"), 3000)
}

// sendWebhook posts what Sonarr's and Radarr's webhook does. One of their own
// events goes on exactly as they sent it; anything else has the same first
// fields. "notice" is BackTrackarr's reading of it.
func (e *Engine) sendWebhook(ctx context.Context, c NotifyConnection, n Notice) error {
	code, _, err := e.post(ctx, c, c.Method, c.URL, webhookBody(e, n))
	return answerError("The webhook", code, "", err)
}

func webhookBody(e *Engine, n Notice) map[string]any {
	body := map[string]any{}
	if len(n.raw) == 0 || json.Unmarshal(n.raw, &body) != nil || body == nil {
		event := n.Event
		if _, trigger, ok := strings.Cut(n.mute, "|"); ok {
			event = trigger
		}
		body = map[string]any{"eventType": event, "instanceName": firstNonEmpty(n.From, "BackTrackarr"), "applicationUrl": e.cfg.BaseURL}
	}
	fields := []map[string]string{}
	for _, f := range n.Fields {
		if f[1] != "" {
			fields = append(fields, map[string]string{"name": f[0], "value": f[1]})
		}
	}
	body["notice"] = map[string]any{"title": n.Title, "message": n.Description, "from": firstNonEmpty(n.From, "BackTrackarr"), "link": e.noticeLink(n),
		"fields": fields, "at": n.At.UTC().Format(time.RFC3339)}
	return body
}

// sendApprise asks an Apprise API server to pass a notice on.
func (e *Engine) sendApprise(ctx context.Context, c NotifyConnection, n Notice) error {
	kind := c.Type
	if kind == "" {
		switch noticeColor(n) {
		case 0xf85149:
			kind = "failure"
		case 0x3fb950:
			kind = "success"
		default:
			kind = "info"
		}
	}
	text := noticeText(n)
	if link := e.noticeLink(n); link != "" {
		text = strings.TrimSpace(text + "\n" + link)
	}
	body := map[string]any{"title": cut(n.Title, 250), "body": firstNonEmpty(text, n.Title), "type": kind}
	to := strings.TrimRight(c.URL, "/ ") + "/notify"
	if c.ConfigKey != "" {
		to += "/" + url.PathEscape(c.ConfigKey)
	} else {
		body["urls"] = c.Stateless
	}
	if c.Tags != "" {
		body["tag"] = c.Tags
	}
	code, msg, err := e.post(ctx, c, http.MethodPost, to, body)
	var said struct{ Error string }
	_ = json.Unmarshal(msg, &said)
	switch {
	case err != nil:
	case code == http.StatusNoContent && c.ConfigKey != "": // its way of saying there is nothing under that key
		return errors.New("Apprise has nothing saved under that configuration key")
	case code == http.StatusFailedDependency:
		return errors.New("Apprise couldn't pass it on to at least one service. Look at its log")
	}
	return answerError("Apprise", code, said.Error, err)
}

type telegramAnswer struct {
	Description string
	Parameters  struct {
		RetryAfter int `json:"retry_after"`
	}
}

func (e *Engine) sendTelegram(ctx context.Context, c NotifyConnection, n Notice) error {
	title := cut(n.Title, 250)
	if c.AppName {
		title = "BackTrackarr - " + title
	}
	text := "<b>" + html.EscapeString(title) + "</b>\n" + html.EscapeString(noticeText(n))
	if link := e.noticeLink(n); link != "" {
		label := "Open"
		if n.URL != "" || n.Link == "" {
			label = "Open in BackTrackarr"
		}
		text += "\n<a href=\"" + html.EscapeString(link) + "\">" + label + "</a>"
	}
	body := map[string]any{"chat_id": c.ChatID, "text": text, "parse_mode": "HTML", "disable_notification": c.Silent || n.silent,
		"link_preview_options": map[string]bool{"is_disabled": true}}
	if c.TopicID > 0 {
		body["message_thread_id"] = c.TopicID
	}
	code, msg, err := e.post(ctx, NotifyConnection{}, http.MethodPost, telegramAPI+"/bot"+c.BotToken+"/sendMessage", body)
	var said telegramAnswer
	_ = json.Unmarshal(msg, &said)
	switch {
	case err != nil:
	case code == http.StatusUnauthorized || code == http.StatusNotFound:
		return errors.New("Telegram doesn't know this bot token")
	case strings.Contains(said.Description, "chat not found"):
		return errors.New("Telegram can't find that chat. Check the chat ID, and that the bot has had a message there")
	case strings.Contains(said.Description, "message thread not found"):
		return errors.New("Telegram can't find that topic. Check the topic ID")
	case code == http.StatusTooManyRequests:
		if wait := time.Duration(said.Parameters.RetryAfter) * time.Second; wait > 0 && wait <= 30*time.Second {
			_ = sleepCtx(ctx, wait)
		}
	}
	return answerError("Telegram", code, said.Description, err)
}

// TelegramChat finds the chat that last wrote to a bot, so nobody has to look
// up its number.
func (e *Engine) TelegramChat(ctx context.Context, token string) (id, name string, err error) {
	if !telegramToken.MatchString(token) {
		return "", "", NotifyConnection{Kind: ConnTelegram}.Check()
	}
	e.notes.init()
	code, msg, err := e.post(ctx, NotifyConnection{}, http.MethodPost, telegramAPI+"/bot"+token+"/getUpdates", map[string]any{"timeout": 0})
	if code == http.StatusUnauthorized || code == http.StatusNotFound {
		return "", "", errors.New("Telegram doesn't know this bot token")
	}
	if err = answerError("Telegram", code, "", err); err != nil {
		return "", "", err
	}
	type chat struct {
		ID              int64
		Title, Username string
	}
	type message struct{ Chat chat }
	var got struct {
		Result []struct {
			Message      *message
			ChannelPost  *message `json:"channel_post"`
			MyChatMember *message `json:"my_chat_member"`
		}
	}
	_ = json.Unmarshal(msg, &got)
	for i := len(got.Result) - 1; i >= 0; i-- {
		for _, m := range []*message{got.Result[i].Message, got.Result[i].ChannelPost, got.Result[i].MyChatMember} {
			if m != nil && m.Chat.ID != 0 {
				return strconv.FormatInt(m.Chat.ID, 10), firstNonEmpty(m.Chat.Title, firstNonEmpty(m.Chat.Username, "your chat")), nil
			}
		}
	}
	return "", "", errors.New("the bot hasn't had a message yet. Send it any message in Telegram, then save again")
}

// post sends JSON and returns the answer. An address can hold a secret, so
// errors never carry it.
func (e *Engine) post(ctx context.Context, c NotifyConnection, method, to string, body any) (int, []byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, to, bytes.NewReader(b))
	if err != nil {
		return 0, nil, errors.New("the address isn't valid")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "BackTrackarr")
	if c.Username != "" || c.Password != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	for _, h := range c.Headers {
		if strings.EqualFold(h[0], "Host") {
			req.Host = h[1]
		}
		req.Header.Set(h[0], h[1])
	}
	// Not followed elsewhere: the password and headers are for this address.
	client := http.Client{Timeout: 15 * time.Second, Transport: e.notes.httpClient().Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, errTryLater
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, msg, nil
}

// answerError puts an answer in plain words; nil when it was accepted.
func answerError(who string, code int, said string, err error) error {
	switch {
	case errors.Is(err, errTryLater):
		return fmt.Errorf("%s couldn't be reached: %w", who, err)
	case err != nil:
		return err
	case code < 300:
		return nil
	case code < 400:
		return fmt.Errorf("%s sent it on to another address (%d). Use the final address instead", who, code)
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return fmt.Errorf("%s didn't accept the sign-in (%d)", who, code)
	case code == http.StatusTooManyRequests || code >= 500:
		return fmt.Errorf("%s answered with an error (%d): %w", who, code, errTryLater)
	case said != "":
		return fmt.Errorf("%s says: %s", who, strings.TrimSuffix(cut(said, 200), "."))
	}
	return fmt.Errorf("%s refused it (%d)", who, code)
}
