package core

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// Notifications. They go to BackTrackarr itself (its notification center and
// the Android app) with nothing to set up, and to whatever else was added:
// see notify_connections.go. Discord, here, is one of those. Each kind can
// have a channel of its own there and someone to @mention, and BackTrackarr
// posts straight to webhooks you create, with nobody in between.

// The kinds of event, in the order the page lists them.
var NotifyEvents = []NotifyEventInfo{
	{"watched", "Someone finished something", "A movie or episode counted as watched, live from Plex or another player (not from imports).", 0x3fb950, true},
	{"playing", "Someone started playing", "Playback started. Pauses and resumes don't count again.", 0x58a6ff, true},
	{"ready", "A new episode is ready", "An episode Sonarr expected has aired and its file has arrived.", 0xfb923c, false},
	{"digest", "Coming soon, once a day", "Each morning, what airs or releases in the next two days.", 0xa371f7, false},
	{"backup", "A backup finished", "Each scheduled backup of BackTrackarr's own database that was made and passed its check.", 0x3fb950, false},
	{"backup_failed", "A backup failed", "A scheduled backup couldn't be made, or its copy failed its check twice.", 0xf85149, false},
	{"deleted", "Auto-delete removed a recording", "Each DVR recording auto-delete or Delete now removes from Plex. Files removed through Sonarr or Radarr are announced by those apps, below.", 0x8b949e, false},
	{"delete_failed", "Auto-delete couldn't remove a file", "A delete that Sonarr, Radarr or Plex refused.", 0xf85149, false},
	{"alert", "Something needs attention", "The alerts shown at the top of every page: backups, health checks, the database.", 0xf85149, false},
	{"job_failed", "A job failed", "An import, archive, backup or other job ended with an error.", 0xd29922, false},
	{"update_ready", "An app update is ready", "A new version of something Portainer runs, or of Portainer itself. Many at once share one notice. On unless you switch it off.", 0x58a6ff, false},
	{"update_done", "An app was updated", "An update from App updates was applied, and the app is back. On unless you switch it off.", 0x3fb950, false},
	{"update_failed", "An app update failed", "An update from App updates couldn't be applied, or the app hasn't come back. On unless you switch it off.", 0xf85149, false},
	{"recorded", "A recording finished", "A DVR recording in Plex ended. Frontarr tells BackTrackarr, so this needs Frontarr.", 0x3fb950, false},
	{"record_failed", "A recording failed", "Plex couldn't make a DVR recording. Frontarr tells BackTrackarr, so this needs Frontarr.", 0xf85149, false},
	{"request", "Someone asked for something", "A request from someone you invited (a title, a download, more access), its answer, and someone joining. On unless you switch it off.", 0xe3b341, false},
}

// notifyOnByDefault are kinds that are sent before they are first set up.
var notifyOnByDefault = map[string]bool{"request": true, "update_ready": true, "update_done": true, "update_failed": true}

// NotifyOnByDefault reports a kind that is sent before it is first set up.
func NotifyOnByDefault(id string) bool { return notifyOnByDefault[id] }

// NotifyEventInfo describes one kind of event for the settings page.
type NotifyEventInfo struct {
	ID, Label, Help string
	Color           int
	PerPerson       bool // can be limited to some people
}

// NotifyChannel is one Discord webhook.
type NotifyChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"` // a secret: anyone with it can post there
	// DiscordID is the Discord channel it posts to, known when BackTrackarr
	// made the webhook itself.
	DiscordID string `json:"discord_id,omitempty"`
}

// NotifyRule is what happens for one kind of event.
type NotifyRule struct {
	On      bool     `json:"on"`
	Channel string   `json:"channel"`
	Mention string   `json:"mention,omitempty"` // @here, a role id, or <@&role>/<@user>
	People  []string `json:"people,omitempty"`  // only these people; empty means everyone
}

// NotifySettings is everything on the Notifications page.
type NotifySettings struct {
	Channels   []NotifyChannel       `json:"channels"`
	Rules      map[string]NotifyRule `json:"rules"`
	DigestHour int                   `json:"digest_hour"` // local hour for the daily digest
	// Arr is what each Sonarr, Radarr or Whisparr instance's own events do.
	Arr map[string]ArrNotify `json:"arr,omitempty"`
	// BotToken lets BackTrackarr read your Discord servers' channels, so a
	// channel is picked from a list rather than pasted. A secret.
	BotToken string `json:"bot_token,omitempty"`
	// Connections are the other places notices go; see notify_connections.go.
	Connections []NotifyConnection `json:"connections,omitempty"`
	// Muted kinds go to no connection, whatever each one picked.
	Muted map[string]bool `json:"muted,omitempty"`
	// RecordKinds: the two kinds about recordings, which came later, were
	// ticked once for BackTrackarr itself. Unticked after that, they stay so.
	RecordKinds bool `json:"record_kinds,omitempty"`
}

const (
	notifyKey      = "notify|settings"
	notifyFailKey  = "notify|failing|" // + channel id: consecutive failures
	notifySentKey  = "notify|sent|"    // + a key: sent once already
	notifyCooldown = 10 * time.Minute  // the same event about the same thing
	notifyGiveUp   = 6                 // failures in a row before a channel is paused, as Notifiarr does
)

var discordWebhook = regexp.MustCompile(`^https://(?:(?:ptb|canary)\.)?discord(?:app)?\.com/api/webhooks/\d+/[\w-]+$`)

// ValidWebhook says whether a URL is a Discord webhook.
func ValidWebhook(u string) bool { return discordWebhook.MatchString(strings.TrimSpace(u)) }

// webhookAllowed is ValidWebhook, unless a test uses a stand-in Discord.
// Atomic, because senders read it in the background.
func webhookAllowed(hook string) bool { return anyWebhook.Load() || ValidWebhook(hook) }

var anyWebhook atomic.Bool

func (e *Engine) NotifySettings(ctx context.Context) NotifySettings {
	if l := lookOf(ctx); l != nil {
		return l.settings()
	}
	s := NotifySettings{Rules: map[string]NotifyRule{}, DigestHour: 8}
	if v, _ := e.st.GetKV(ctx, notifyKey); v != "" {
		_ = json.Unmarshal([]byte(v), &s)
	}
	if s.Rules == nil {
		s.Rules = map[string]NotifyRule{}
	}
	e.tidyConnections(ctx, &s)
	return s
}

func (e *Engine) SetNotifySettings(ctx context.Context, s NotifySettings) error {
	for i := range s.Channels {
		if s.Channels[i].ID == "" {
			s.Channels[i].ID = newNotifyID()
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return e.st.SetKV(ctx, notifyKey, string(b))
}

func newNotifyID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ChannelFailing is how many posts to a channel have failed in a row.
func (e *Engine) ChannelFailing(ctx context.Context, id string) int {
	v, _ := e.st.GetKV(ctx, notifyFailKey+id)
	n, _ := strconv.Atoi(v)
	return n
}

// Notice is one message.
type Notice struct {
	Event       string
	Title       string
	URL         string // opens the title in BackTrackarr
	Description string
	Fields      [][2]string
	Person      string // who it is about, for rules limited to some people
	Dedupe      string // the same Dedupe within the cooldown is sent once
	At          time.Time
	// Channel sends the notice to that channel whatever the rules say, with
	// Mention; Color replaces the event's own. For notices that carry their
	// own rule, like an instance's events.
	Channel, Mention string
	Color            int
	// Link is a full address to open, for a notice about something outside
	// BackTrackarr; From names who it is from in place of BackTrackarr.
	Link, From string
	// About is the title it is about, when its URL doesn't say; Lines is
	// the title of each line of Description, for a notice listing several.
	// Both let people with Plex libraries or sections hidden from them
	// not see it.
	About *NoticeAbout
	Lines []NoticeAbout

	logID  int64    // its line in the recent-notices log
	mute   string   // the rule it came under, for the Mute button: "app:x|trigger", "Sonarr|grab" or "event|watched"
	repeat []string // what it announces, one key each: when all were announced lately, it is a repeat
	raw    []byte   // what a Sonarr, Radarr or Whisparr sent, for a webhook to pass on
	// noMain: switched off under Discord, so only its connections get it.
	noMain  bool
	to      string // the connection it is queued for, "" for Discord
	ownLine bool   // that connection is the first place it went, so its log line is about it
	beside  bool   // BackTrackarr has it already, so Discord is noted beside it like a connection
	silent  bool   // posted without a ping: Discord's SUPPRESS_NOTIFICATIONS
	// critical: something is broken or could be lost. It reaches the
	// notification center even when its kind is muted or paused.
	critical bool
}

type notifier struct {
	once   sync.Once
	queues map[string]chan Notice // one per channel, so a busy one holds nobody else up
	mu     sync.Mutex
	recent map[string]time.Time
	client *http.Client

	logMu  sync.Mutex
	log    []NoticeLog
	logSeq int64
	logGot bool

	servers keptServers // the bot's Discord servers, for the settings page
	quietMu sync.Mutex  // the paused and silent kinds

	senders sync.WaitGroup // one per queue; they end with the engine's context
}

func (nt *notifier) init() {
	nt.once.Do(func() {
		nt.queues = map[string]chan Notice{}
		nt.recent = map[string]time.Time{}
		nt.client = &http.Client{Timeout: 15 * time.Second}
	})
}

// errTryLater: Discord asked to wait or couldn't be reached. The notice is
// kept and tried again; it isn't the channel's fault.
var errTryLater = errors.New("it will be tried again")

const (
	notifyKeepTrying = 15 * time.Minute // how long one notice is retried before it is given up on
	notifyProbeEvery = 10 * time.Minute // how often a paused channel is tried again by itself
	notifyProbeKey   = "notify|probe|"  // + channel id: when a paused channel was last tried
)

// notifyBackoff is the wait before each retry of one notice; tests shorten it.
var notifyBackoff = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute}

// Notify sends a notice if its kind is switched on. It never waits: notices
// queue up and go out in order, a few at a time per Discord's limits.
func (e *Engine) Notify(n Notice) {
	e.notes.init()
	if n.At.IsZero() {
		n.At = time.Now()
	}
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	set := e.NotifySettings(ctx)
	if key := noticeKind(n); key == frontarrKind && set.Muted[key] {
		e.logNotice(ctx, n, "", "not sent", "You muted Frontarr's messages")
		return
	}
	conns := e.connectionsFor(set, n)
	var ch *NotifyChannel
	why := ""
	if !n.noMain {
		ch, _, why = e.noticeRoute(ctx, n, "")
	}
	if ch == nil && len(conns) == 0 {
		if why != "" { // switched on, but nowhere to go
			e.logNotice(ctx, n, "", "not sent", why)
		}
		return
	}
	// A kind paused for now is still written down, but not sent.
	key := noticeKind(n)
	if q, ok := e.kindQuiet(ctx, key); ok {
		if q.pausedAt(time.Now()) {
			conns = slices.DeleteFunc(conns, func(c NotifyConnection) bool { return !n.critical || c.Kind != ConnHere })
			if ch = nil; len(conns) == 0 {
				e.logNotice(ctx, n, "", "paused", "Paused "+q.untilText())
				return
			}
		}
		n.silent = q.Silent
	}
	// BackTrackarr's own center comes first: a notice it has has arrived,
	// however the other places it goes to do.
	var logID int64
	conns = slices.DeleteFunc(conns, func(c NotifyConnection) bool {
		if c.Kind != ConnHere {
			return false
		}
		if n.Dedupe == "" || !e.sentLately(c.ID+"|"+n.Event+"|"+n.Dedupe) {
			logID = e.logNotice(ctx, n, "BackTrackarr", "sent", "")
		}
		return true
	})
	if ch != nil && (n.Dedupe == "" || !e.sentLately(n.Event+"|"+n.Dedupe)) {
		n := n
		if n.beside = logID != 0; n.beside {
			n.logID = logID
			e.noticeWent(ctx, n, ch.Name, "waiting", "")
		} else {
			logID = e.logNotice(ctx, n, ch.Name, "waiting", "")
			n.logID = logID
		}
		if !e.queueFor(ch.ID, n) {
			e.noticeWent(ctx, n, ch.Name, "not sent", "Too many at once for this channel, so this one was dropped")
		}
	}
	e.alsoSend(ctx, n, conns, logID)
}

// sentLately says whether the same thing went out within the cooldown, and
// remembers it from now on.
func (e *Engine) sentLately(key string) bool {
	e.notes.mu.Lock()
	defer e.notes.mu.Unlock()
	if last, seen := e.notes.recent[key]; seen && time.Since(last) < notifyCooldown {
		return true
	}
	e.notes.recent[key] = time.Now()
	for k, t := range e.notes.recent {
		if time.Since(t) > notifyCooldown {
			delete(e.notes.recent, k)
		}
	}
	return false
}

// queueFor hands a notice to one channel's or connection's sender. false: a
// flood, so it is dropped rather than holding anything up.
func (e *Engine) queueFor(id string, n Notice) bool {
	e.notes.mu.Lock()
	q := e.notes.queues[id]
	if q == nil {
		q = make(chan Notice, 500)
		e.notes.queues[id] = q
		e.notes.senders.Go(func() { e.sendNotices(q) })
	}
	e.notes.mu.Unlock()
	select {
	case q <- n:
		return true
	default:
		return false
	}
}

// sendNotices sends one channel's notices in order. A notice Discord asks to
// wait for, or that can't get through, is tried again rather than lost.
func (e *Engine) sendNotices(q chan Notice) {
	for {
		select {
		case <-e.ctx.Done():
			return
		case n := <-q:
			queued, name, busy := time.Now(), "", "Discord asked to wait; trying again"
			if n.to != "" {
				c, _ := e.connection(e.ctx, n.to)
				name, busy = c.Name, c.Label()+" couldn't be reached; trying again"
			} else if n.beside {
				if ch, _, _ := e.noticeRoute(e.ctx, n, ""); ch != nil {
					name = ch.Name
				} else {
					name = "Discord"
				}
			}
			if why := e.offSinceQueued(n); why != "" {
				e.noticeWent(e.ctx, n, name, "not sent", why)
				continue
			}
			for try := 0; ; try++ {
				ctx, cancel := context.WithTimeout(e.ctx, time.Minute)
				err := e.deliver(ctx, n, "")
				cancel()
				if err == nil {
					e.noticeWent(e.ctx, n, name, "sent", "")
					break
				}
				if !errors.Is(err, errTryLater) || time.Since(queued) > notifyKeepTrying {
					e.noticeWent(e.ctx, n, name, "not sent", strings.ToUpper(err.Error()[:1])+err.Error()[1:])
					break
				}
				e.noticeWent(e.ctx, n, name, "waiting", busy)
				select {
				case <-e.ctx.Done():
					return
				case <-time.After(notifyBackoff[min(try, len(notifyBackoff)-1)]):
				}
			}
		}
	}
}

// offSinceQueued says why a notice that was waiting its turn shouldn't go
// after all: its kind was muted or paused meanwhile. "" sends it.
func (e *Engine) offSinceQueued(n Notice) string {
	key := noticeKind(n)
	if key == "" {
		return ""
	}
	set := e.NotifySettings(e.ctx)
	muted := set.Muted[key] || !onlyMuted(key) && kindOff(set, key, false)
	if n.to != "" {
		c, _ := e.connection(e.ctx, n.to)
		muted = set.Muted[key] || !c.wants(set, key)
	}
	if muted {
		return "You muted this kind while it waited its turn"
	}
	if e.KindPaused(e.ctx, key) {
		return "You paused this kind while it waited its turn"
	}
	return ""
}

// noticeRoute works out where a notice goes: its channel and who to
// mention. A nil channel with no reason means its kind is switched off.
func (e *Engine) noticeRoute(ctx context.Context, n Notice, onlyChannel string) (*NotifyChannel, string, string) {
	s := e.NotifySettings(ctx)
	rule, set := s.Rules[n.Event]
	if !set && notifyOnByDefault[n.Event] {
		rule.On = true
	}
	chID := rule.Channel
	if n.Channel != "" {
		rule = NotifyRule{On: true, Channel: n.Channel, Mention: n.Mention}
		chID = n.Channel
	}
	if onlyChannel != "" {
		chID, rule.On = onlyChannel, true
	}
	if !rule.On {
		return nil, "", ""
	}
	if len(rule.People) > 0 && n.Person != "" && !inList(rule.People, n.Person) {
		return nil, "", ""
	}
	for i := range s.Channels {
		if s.Channels[i].ID == chID || (chID == "" && i == 0 && n.Channel == "") {
			return &s.Channels[i], rule.Mention, ""
		}
	}
	return nil, "", "Its channel no longer exists: pick another on Notifications"
}

// deliver posts one notice. With onlyChannel set it goes there whatever the
// rules say (the Test button).
func (e *Engine) deliver(ctx context.Context, n Notice, onlyChannel string) error {
	if n.to != "" {
		c, ok := e.connection(ctx, n.to)
		if !ok {
			return errors.New("that connection was removed")
		}
		if e.stillPaused(ctx, c.ID) {
			return errors.New("paused after repeated failures")
		}
		return e.sent(ctx, c.ID, c.Name, n, e.sendTo(ctx, c, n))
	}
	ch, mention, why := e.noticeRoute(ctx, n, onlyChannel)
	if ch == nil {
		if why != "" {
			return errors.New("no channel for this notification")
		}
		return nil
	}
	if onlyChannel == "" && e.stillPaused(ctx, ch.ID) {
		return errors.New("paused after repeated failures")
	}
	return e.sent(ctx, ch.ID, ch.Name, n, e.postDiscord(ctx, ch.URL, n, mention))
}

// stillPaused: too many failed in a row. It is tried again by itself now and
// then, so one that was fixed elsewhere works again without a press.
func (e *Engine) stillPaused(ctx context.Context, id string) bool {
	if e.ChannelFailing(ctx, id) < notifyGiveUp {
		return false
	}
	last, _ := e.st.GetKV(ctx, notifyProbeKey+id)
	at, _ := strconv.ParseInt(last, 10, 64)
	return time.Since(time.Unix(at, 0)) < notifyProbeEvery
}

// sent counts how a channel or connection does, and passes err on.
func (e *Engine) sent(ctx context.Context, id, name string, n Notice, err error) error {
	if errors.Is(err, errTryLater) {
		return err // not the channel's fault: nothing is counted against it
	}
	fails := 0
	if err != nil {
		fails = e.ChannelFailing(ctx, id) + 1
		e.log.Warn("notification not sent", "channel", name, "event", n.Event, "err", err)
		if fails == notifyGiveUp {
			what, fix := "Discord channel", "its webhook"
			if _, ok := e.connection(ctx, id); ok {
				what, fix = "Connection", "its settings"
			}
			e.setAlert(ctx, "notify|"+id, what+" \""+name+"\" refused "+strconv.Itoa(notifyGiveUp)+" notifications in a row, so it is paused. Check "+fix+" on the Notifications page, then press Test. It is also tried again by itself every 10 minutes.")
		}
		if fails >= notifyGiveUp {
			_ = e.st.SetKV(context.WithoutCancel(ctx), notifyProbeKey+id, strconv.FormatInt(time.Now().Unix(), 10))
		}
	} else if e.ChannelFailing(ctx, id) > 0 {
		e.setAlert(ctx, "notify|"+id, "")
	}
	_ = e.st.SetKV(context.WithoutCancel(ctx), notifyFailKey+id, strconv.Itoa(fails))
	return err
}

func colorFor(event string) int {
	for _, ev := range NotifyEvents {
		if ev.ID == event {
			return ev.Color
		}
	}
	return 0x8b949e
}

func noticeColor(n Notice) int {
	if n.Color != 0 {
		return n.Color
	}
	return colorFor(n.Event)
}

// mentionText turns what was typed into what Discord expects.
func mentionText(m string) string {
	m = strings.TrimSpace(m)
	switch {
	case m == "":
		return ""
	case m == "@here" || m == "@everyone" || strings.HasPrefix(m, "<@"):
		return m
	case regexp.MustCompile(`^\d{5,25}$`).MatchString(m):
		return "<@&" + m + ">" // a bare id: a role, the usual thing to ping
	}
	return ""
}

func (e *Engine) postDiscord(ctx context.Context, hook string, n Notice, mention string) error {
	if !webhookAllowed(hook) {
		return errors.New("not a Discord webhook address")
	}
	type field struct {
		Name   string `json:"name"`
		Value  string `json:"value"`
		Inline bool   `json:"inline"`
	}
	embed := map[string]any{
		"title":     cut(n.Title, 250),
		"color":     noticeColor(n),
		"timestamp": n.At.UTC().Format(time.RFC3339),
		"footer":    map[string]string{"text": "BackTrackarr"},
	}
	username := "BackTrackarr"
	if n.From != "" {
		username = cut(n.From, 60)
		embed["footer"] = map[string]string{"text": username + " · through BackTrackarr"}
	}
	if strings.HasPrefix(n.Link, "https://") || strings.HasPrefix(n.Link, "http://") {
		embed["url"] = n.Link
	}
	if n.Description != "" {
		embed["description"] = cut(n.Description, 3900)
	}
	if n.URL != "" && e.cfg.BaseURL != "" {
		embed["url"] = e.cfg.BaseURL + n.URL
	}
	var fields []field
	for _, f := range n.Fields {
		if f[1] != "" && len(fields) < 20 {
			fields = append(fields, field{cut(f[0], 250), cut(f[1], 1000), len(f[1]) < 40})
		}
	}
	// Its own page here, where it can be dismissed or its kind muted.
	if n.logID != 0 && e.cfg.BaseURL != "" {
		page := e.cfg.BaseURL + "/notices/" + strconv.FormatInt(n.logID, 10)
		if _, has := embed["url"]; !has {
			embed["url"] = page
		}
		fields = append(fields, field{"In BackTrackarr", "[Open, dismiss or mute](" + page + ")", true})
	}
	if len(fields) > 0 {
		embed["fields"] = fields
	}
	body := map[string]any{
		"username":         username,
		"embeds":           []any{embed},
		"allowed_mentions": map[string]any{"parse": []string{"roles", "users", "everyone"}},
	}
	if m := mentionText(mention); m != "" {
		body["content"] = m
	}
	if n.silent {
		body["flags"] = 4096 // SUPPRESS_NOTIFICATIONS: posted, but nobody's phone buzzes
	}
	b, _ := json.Marshal(body)
	for attempt := 0; attempt < 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, hook, bytes.NewReader(b))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := e.notes.httpClient().Do(req)
		if err != nil {
			return fmt.Errorf("couldn't reach Discord: %w", errTryLater) // the address holds the secret: never pass the raw error on
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		switch {
		case resp.StatusCode < 300:
			return nil
		case resp.StatusCode == http.StatusTooManyRequests:
			var rl struct {
				RetryAfter float64 `json:"retry_after"`
			}
			_ = json.Unmarshal(msg, &rl)
			wait := time.Duration(rl.RetryAfter*float64(time.Second)) + 250*time.Millisecond
			if wait > 20*time.Second {
				wait = 20 * time.Second
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(wait):
			}
		case resp.StatusCode >= 500:
			time.Sleep(2 * time.Second)
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized:
			return errors.New("Discord says this webhook no longer exists")
		default:
			return fmt.Errorf("Discord refused it (%d)", resp.StatusCode)
		}
	}
	return fmt.Errorf("Discord kept asking to wait: %w", errTryLater)
}

func (n *notifier) httpClient() *http.Client {
	if n.client == nil {
		return http.DefaultClient
	}
	return n.client
}

func cut(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

// TestNotify sends a sample notice to one channel now and says how it went.
func (e *Engine) TestNotify(ctx context.Context, channel string) error {
	e.Notify(Notice{Event: "noop"}) // starts the sender, so the client is set up
	return e.deliver(ctx, Notice{Event: "watched", Title: "BackTrackarr can post here", Description: "This is a test from the Notifications page. Real notifications look like this.",
		Fields: [][2]string{{"Who", "you"}, {"When", time.Now().Local().Format("Mon Jan 2, 3:04 pm")}}, At: time.Now()}, channel)
}

// ---------- the events ----------

func (e *Engine) notifyWatched(ev model.Event) {
	if strings.Contains(ev.Source, "import") || ev.Private {
		return
	}
	n := Notice{Event: "watched", Title: ev.Media.Display(), Person: ev.User, Dedupe: ev.User + "|" + ev.Media.Display(), At: ev.At,
		Fields: [][2]string{{"Who", e.PersonName(context.Background(), ev.User)}, {"On", ev.Player}, {"From", ev.Source}}}
	n.URL = titleLink(ev.Media)
	n.About = aboutMedia(ev.Media)
	e.Notify(n)
}

func (e *Engine) notifyPlaying(ev model.Event) {
	if ev.Private {
		return
	}
	e.Notify(Notice{Event: "playing", Title: ev.Media.Display(), Person: ev.User, Dedupe: ev.User + "|" + ev.Media.Display(),
		URL: titleLink(ev.Media), About: aboutMedia(ev.Media), Fields: [][2]string{{"Who", e.PersonName(context.Background(), ev.User)}, {"On", ev.Player}}})
}

func aboutMedia(m model.Media) *NoticeAbout {
	switch m.Kind {
	case model.Episode:
		return &NoticeAbout{Kind: "show", Title: m.ShowTitle}
	case model.Movie:
		return &NoticeAbout{Kind: "movie", Title: m.Title, Year: m.Year}
	}
	return nil
}

func titleLink(m model.Media) string {
	switch m.Kind {
	case model.Episode:
		return "/show?" + url.Values{"t": {m.ShowTitle}, "s": {strconv.Itoa(m.Season)}}.Encode()
	case model.Movie:
		return "/find?" + url.Values{"kind": {"movie"}, "q": {m.Title}}.Encode()
	}
	return ""
}

// notifyOnce sends a notice the first time its key is seen, ever.
func (e *Engine) notifyOnce(ctx context.Context, key string, n Notice) {
	if v, _ := e.st.GetKV(ctx, notifySentKey+key); v != "" {
		return
	}
	_ = e.st.SetKV(ctx, notifySentKey+key, strconv.FormatInt(time.Now().Unix(), 10))
	e.Notify(n)
}

// RunNotifications sends the daily digest at its hour.
func (e *Engine) RunNotifications(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s := e.NotifySettings(ctx)
		now := time.Now().Local()
		if kindOff(s, "event|digest", false) && !s.elsewhere("event|digest") || now.Hour() != s.DigestHour {
			continue
		}
		day := now.Format("2006-01-02")
		if v, _ := e.st.GetKV(ctx, notifySentKey+"digest"); v == day {
			continue
		}
		_ = e.st.SetKV(ctx, notifySentKey+"digest", day)
		e.sendDigest(ctx)
	}
}

func (e *Engine) sendDigest(ctx context.Context) {
	next, err := e.UpNext(ctx, e.defaultUser(ctx))
	if err != nil {
		return
	}
	until := time.Now().Add(48 * time.Hour).Unix()
	var lines []string
	var about []NoticeAbout
	soon := append([]ComingSoon(nil), next.Soon...)
	sort.SliceStable(soon, func(a, b int) bool { return soon[a].At < soon[b].At })
	for _, s := range soon {
		if s.At > until || len(lines) >= 25 {
			continue
		}
		when := time.Unix(s.At, 0).Local().Format("Mon 3:04 pm")
		if s.DateOnly {
			when = time.Unix(s.At, 0).UTC().Format("Mon Jan 2")
		}
		line := "**" + s.Title + "**"
		if s.Detail != "" {
			line += " " + s.Detail
		}
		lines = append(lines, when+" · "+line+" ("+s.What+")")
		about = append(about, NoticeAbout{Kind: s.Kind, Title: s.Title})
	}
	if len(lines) == 0 {
		return
	}
	e.Notify(Notice{Event: "digest", Title: "Coming soon", Description: strings.Join(lines, "\n"), URL: "/", Lines: about})
}
