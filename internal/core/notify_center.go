package core

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

// The notification center: every notice has its own page, where it can be
// dismissed, its kind paused for a while, posted silently, or muted for
// good. A kind is one rule a notice came under (see Notice.mute):
// "event|watched", "Sonarr|grab" or "app:tautulli|on_buffer".

// KindQuiet is what has been done to one kind short of muting it.
type KindQuiet struct {
	Until   int64 `json:"until,omitempty"`   // paused until then
	Forever bool  `json:"forever,omitempty"` // paused until turned back on
	Silent  bool  `json:"silent,omitempty"`  // posted without a ping
}

func (q KindQuiet) pausedAt(t time.Time) bool { return q.Forever || q.Until > t.Unix() }

func (q KindQuiet) untilText() string {
	if q.Forever {
		return "until it is turned back on"
	}
	return "until " + time.Unix(q.Until, 0).Local().Format("Mon Jan 2, 3:04 pm")
}

const noticeQuietKey = "notify|quiet"

// noticeKind is the kind a notice comes under.
func noticeKind(n Notice) string {
	if n.mute != "" {
		return n.mute
	}
	if n.Event == "frontarr" {
		return frontarrKind
	}
	if n.Event != "" && n.Channel == "" {
		return "event|" + n.Event
	}
	return ""
}

func (e *Engine) quietKinds(ctx context.Context) map[string]KindQuiet {
	if l := lookOf(ctx); l != nil {
		return l.quiet()
	}
	m := map[string]KindQuiet{}
	if v, _ := e.st.GetKV(ctx, noticeQuietKey); v != "" {
		_ = json.Unmarshal([]byte(v), &m)
	}
	return m
}

func (e *Engine) kindQuiet(ctx context.Context, key string) (KindQuiet, bool) {
	if key == "" {
		return KindQuiet{}, false
	}
	q, ok := e.quietKinds(ctx)[key]
	return q, ok
}

// setQuiet changes one kind, and its partner with it.
func (e *Engine) setQuiet(ctx context.Context, key string, change func(*KindQuiet)) error {
	keys := e.withPartner(ctx, key) // before the lock: it reads the settings
	e.notes.quietMu.Lock()
	defer e.notes.quietMu.Unlock()
	m := e.quietKinds(ctx)
	now := time.Now()
	for _, key := range keys {
		q := m[key]
		change(&q)
		if !q.pausedAt(now) {
			q.Until = 0
		}
		if q == (KindQuiet{}) {
			delete(m, key)
		} else {
			m[key] = q
		}
	}
	for k, old := range m { // pauses that ran out, and nothing else, are forgotten
		if !old.Silent && !old.pausedAt(now) {
			delete(m, k)
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return e.st.SetKV(ctx, noticeQuietKey, string(b))
}

// PauseKind pauses one kind for d, until turned back on with d < 0, or
// resumes it with d == 0. A paused kind is still listed as paused, not sent.
func (e *Engine) PauseKind(ctx context.Context, key string, d time.Duration) error {
	if _, _, ok := e.MuteInfo(ctx, key); !ok {
		return errors.New("that kind of notice is unknown")
	}
	return e.setQuiet(ctx, key, func(q *KindQuiet) {
		q.Until, q.Forever = 0, false
		switch {
		case d < 0:
			q.Forever = true
		case d > 0:
			q.Until = time.Now().Add(d).Unix()
		}
	})
}

// SetSilent posts one kind without a ping, or with one again.
func (e *Engine) SetSilent(ctx context.Context, key string, silent bool) error {
	if _, _, ok := e.MuteInfo(ctx, key); !ok {
		return errors.New("that kind of notice is unknown")
	}
	return e.setQuiet(ctx, key, func(q *KindQuiet) { q.Silent = silent })
}

// KindState is one kind of notice as the center shows it.
type KindState struct {
	Key, App, Label, Help string
	AppKey                string // the app's key on Notifications: "event", an instance's name or "app:x"
	AppOff                bool   // Discord is set up, and this app's notices are switched off for it
	Muted                 bool
	Paused                bool
	Until                 int64 // when a pause ends; 0 with Paused: until turned back on
	Silent                bool
	Partner, PartnerLabel string // the kind that is muted, paused and turned on with this one
}

// State is "on", "silent", "paused" or "muted", the strongest that applies.
func (k KindState) State() string {
	switch {
	case k.Muted:
		return "muted"
	case k.Paused:
		return "paused"
	case k.Silent:
		return "silent"
	}
	return "on"
}

// KindInfo describes one kind; ok is false for one that isn't known.
func (e *Engine) KindInfo(ctx context.Context, key string) (KindState, bool) {
	label, muted, ok := e.MuteInfo(ctx, key)
	if !ok {
		return KindState{}, false
	}
	k := KindState{Key: key, Label: label, Muted: muted, App: e.KindApp(ctx, key)}
	if p, ok := e.KindPartner(ctx, key); ok {
		k.Partner = p
		k.PartnerLabel, _, _ = e.MuteInfo(ctx, p)
	}
	from, id, _ := strings.Cut(key, "|")
	k.AppKey = from
	if from == "event" {
		for _, ev := range NotifyEvents {
			if ev.ID == id {
				k.Help = ev.Help
			}
		}
	} else {
		t, _ := e.kindTrigger(ctx, key)
		k.Help = t.Help
		set := e.NotifySettings(ctx)
		k.AppOff = len(set.Channels) > 0 && !set.Arr[from].On && !onlyMuted(key)
	}
	if q, ok := e.kindQuiet(ctx, key); ok {
		k.Silent = q.Silent
		if q.pausedAt(time.Now()) {
			k.Paused = true
			if !q.Forever {
				k.Until = q.Until
			}
		}
	}
	return k, true
}

// KindApp names the app a kind comes from.
func (e *Engine) KindApp(ctx context.Context, key string) string {
	from, _, _ := strings.Cut(key, "|")
	if from == "event" {
		return "BackTrackarr"
	}
	if id, ok := strings.CutPrefix(from, AppKeyPrefix); ok {
		for _, a := range e.AppSenders(ctx) {
			if a.ID == id {
				return a.Name
			}
		}
		if key == frontarrKind {
			return "Frontarr"
		}
		return id
	}
	return from
}

// KindPaused says whether a kind is paused now.
func (e *Engine) KindPaused(ctx context.Context, key string) bool {
	q, ok := e.kindQuiet(ctx, key)
	return ok && q.pausedAt(time.Now())
}

// NoticeApp is one app's kinds of notice, for the center's per-app list.
type NoticeApp struct {
	App, Key string // Key: its key on Notifications ("event" for BackTrackarr's own)
	Kinds    []KindState
}

// NoticeKinds lists every app's kinds with what is done to each:
// BackTrackarr's own first, then Sonarr, Radarr and Whisparr, then the rest.
func (e *Engine) NoticeKinds(ctx context.Context) []NoticeApp {
	ctx = e.NoticeLook(ctx)
	var out []NoticeApp
	add := func(app, key string, ids []string) {
		g := NoticeApp{App: app, Key: key}
		for _, id := range ids {
			if k, ok := e.KindInfo(ctx, key+"|"+id); ok {
				g.Kinds = append(g.Kinds, k)
			}
		}
		if len(g.Kinds) > 0 {
			out = append(out, g)
		}
	}
	ids := func(ts []ArrTriggerInfo) []string {
		var s []string
		for _, t := range ts {
			s = append(s, t.ID)
		}
		return s
	}
	var own []string
	for _, ev := range NotifyEvents {
		own = append(own, ev.ID)
	}
	add("BackTrackarr", "event", own)
	for _, in := range e.cfg.Arr {
		add(in.Name, in.Name, ids(TriggersFor(in.Kind)))
	}
	for _, a := range e.AppSenders(ctx) {
		list := ids(a.Triggers)
		if a.ID != "plex" { // Plex's own webhook is read for what it knows
			list = append(list, emptyTrigger)
		}
		add(a.Name, a.Key(), list)
	}
	add("Frontarr", AppKeyPrefix+"frontarr", []string{frontarrInfo.ID})
	// A muted kind of an app that isn't set up any more, or that the app
	// doesn't list, can still be turned back on.
	listed := map[string]bool{}
	for _, g := range out {
		for _, k := range g.Kinds {
			listed[k.Key] = true
		}
	}
	for _, key := range slices.Sorted(maps.Keys(e.NotifySettings(ctx).Muted)) {
		k, ok := e.KindInfo(ctx, key)
		if !ok || !k.Muted || listed[key] {
			continue
		}
		i := slices.IndexFunc(out, func(g NoticeApp) bool { return g.Key == k.AppKey })
		if i < 0 {
			out = append(out, NoticeApp{App: k.App, Key: k.AppKey})
			i = len(out) - 1
		}
		out[i].Kinds = append(out[i].Kinds, k)
	}
	return out
}

// NoticeByID is one notice from the log; ok is false when it is gone.
func (e *Engine) NoticeByID(ctx context.Context, id int64) (NoticeLog, bool) {
	e.notes.logMu.Lock()
	defer e.notes.logMu.Unlock()
	e.loadNoticeLog(ctx)
	for _, l := range e.notes.log {
		if l.ID == id {
			return l, true
		}
	}
	return NoticeLog{}, false
}

// DismissNotices hides notices from the center, or brings them back, and
// says which changed. No ids: every notice up to and including upTo.
func (e *Engine) DismissNotices(ctx context.Context, dismissed bool, upTo int64, ids ...int64) []int64 {
	e.notes.logMu.Lock()
	defer e.notes.logMu.Unlock()
	e.loadNoticeLog(ctx)
	want := map[int64]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var changed []int64
	for i := range e.notes.log {
		l := &e.notes.log[i]
		if (want[l.ID] || (len(ids) == 0 && l.ID <= upTo)) && l.Dismissed != dismissed {
			l.Dismissed = dismissed
			changed = append(changed, l.ID)
		}
	}
	if len(changed) > 0 {
		e.saveNoticeLog(ctx)
	}
	return changed
}
