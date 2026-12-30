package core

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// NoticeLog is one line of what happened to a notice: so "why didn't that
// arrive?" has an answer on the Notifications page.
type NoticeLog struct {
	ID      int64        `json:"id"`
	At      int64        `json:"at"`             // when it came in
	Done    int64        `json:"done,omitempty"` // when it was sent, or given up on
	Title   string       `json:"title"`
	From    string       `json:"from"`
	Channel string       `json:"channel,omitempty"`
	Status  string       `json:"status"` // waiting | sent | not sent
	Why     string       `json:"why,omitempty"`
	Also    []NoticeAlso `json:"also,omitempty"` // the other places it went
	Mute    string       `json:"mute,omitempty"` // the rule it came under; see Notice.mute

	// The notice itself, for its page in the notification center.
	Description string      `json:"desc,omitempty"`
	Fields      [][2]string `json:"fields,omitempty"`
	URL         string      `json:"url,omitempty"`  // the title or page here it is about
	Link        string      `json:"link,omitempty"` // a full address outside BackTrackarr
	Silent      bool        `json:"silent,omitempty"`
	Dismissed   bool        `json:"dismissed,omitempty"` // hidden from the center
	Critical    bool        `json:"critical,omitempty"`  // shown even when its kind is muted

	// Where its title lives, for leaving it out for people it is hidden
	// from; Lines is the same for each line of Description.
	Place NoticePlace   `json:"place,omitempty"`
	Lines []NoticePlace `json:"lines,omitempty"`
}

// Took is how long it waited before it went, in seconds.
func (l NoticeLog) Took() int64 {
	if l.Done == 0 || l.Done < l.At {
		return 0
	}
	return l.Done - l.At
}

const (
	noticeLogKey  = "notify|log"
	noticeLogKeep = 400
)

func (e *Engine) loadNoticeLog(ctx context.Context) {
	if e.notes.logGot {
		return
	}
	e.notes.logGot = true
	if v, _ := e.st.GetKV(ctx, noticeLogKey); v != "" {
		_ = json.Unmarshal([]byte(v), &e.notes.log)
	}
	var senders []AppSender
	for i, l := range e.notes.log {
		if !strings.HasPrefix(l.Mute, "event|") {
			e.notes.log[i].Critical = false // apps' health errors were, for a day
		}
		if l.Mute == "" {
			if senders == nil {
				senders = e.AppSenders(ctx)
			}
			e.notes.log[i].Mute = oldKind(l, senders)
		}
		e.notes.logSeq = max(e.notes.logSeq, l.ID)
	}
}

func (e *Engine) saveNoticeLog(ctx context.Context) {
	if b, err := json.Marshal(e.notes.log); err == nil {
		_ = e.st.SetKV(context.WithoutCancel(ctx), noticeLogKey, string(b))
	}
}

// logNotice adds a line and returns its id.
func (e *Engine) logNotice(ctx context.Context, n Notice, channel, status, why string) int64 {
	from := n.From
	for _, f := range n.Fields {
		if f[0] == "From" && from == "" {
			from = f[1]
		}
	}
	if from == "" {
		from = "BackTrackarr"
	}
	now := time.Now().Unix()
	place, lines := e.noticePlaces(ctx, n) // before the lock: it reads the archive
	e.notes.logMu.Lock()
	defer e.notes.logMu.Unlock()
	e.loadNoticeLog(ctx)
	// The same app being skipped for the same reason, over and over, keeps
	// one line (its latest) so it can't push everything else off the list.
	if status == "not sent" && channel == "" {
		for i := len(e.notes.log) - 1; i >= 0 && i >= len(e.notes.log)-40; i-- {
			if old := e.notes.log[i]; old.Status == status && old.From == from && old.Why == why {
				e.notes.log = append(e.notes.log[:i], e.notes.log[i+1:]...)
				break
			}
		}
	}
	e.notes.logSeq++
	l := NoticeLog{ID: e.notes.logSeq, At: now, Title: cut(n.Title, 160), From: from, Channel: channel, Status: status, Why: why, Mute: noticeKind(n),
		Description: cut(n.Description, 1500), URL: n.URL, Link: n.Link, Silent: n.silent, Critical: n.critical, Place: place, Lines: lines}
	for _, f := range n.Fields {
		if f[1] != "" && len(l.Fields) < 12 {
			l.Fields = append(l.Fields, [2]string{cut(f[0], 80), cut(f[1], 300)})
		}
	}
	if status != "waiting" {
		l.Done = now
	}
	e.notes.log = append(e.notes.log, l)
	if len(e.notes.log) > noticeLogKeep {
		e.notes.log = append([]NoticeLog(nil), e.notes.log[len(e.notes.log)-noticeLogKeep:]...)
	}
	e.saveNoticeLog(ctx)
	return l.ID
}

func (e *Engine) updateNotice(ctx context.Context, id int64, status, why string) {
	if id == 0 {
		return
	}
	e.notes.logMu.Lock()
	defer e.notes.logMu.Unlock()
	for i := range e.notes.log {
		if e.notes.log[i].ID == id {
			e.notes.log[i].Status, e.notes.log[i].Why = status, why
			if status != "waiting" {
				e.notes.log[i].Done = time.Now().Unix()
			}
		}
	}
	e.saveNoticeLog(ctx)
}

// noteSkipped records a message from an app that was received and not
// announced, with the reason.
func (e *Engine) noteSkipped(ctx context.Context, from AppSender, title, why string) {
	n := Notice{Title: title, From: from.Name, mute: from.Key() + "|" + emptyTrigger}
	if q, ok := e.kindQuiet(ctx, n.mute); ok && q.pausedAt(time.Now()) {
		e.logNotice(ctx, n, "", "paused", "Paused "+q.untilText())
		return
	}
	e.logNotice(ctx, n, "", "not sent", why)
}

// The titles of messages with nothing in them.
const (
	emptyTitle         = "A message with no title or text"
	tautulliEmptyTitle = "Tautulli sent a message with nothing in it"
)

// RecentNotices is the latest notices, newest first.
func (e *Engine) RecentNotices(ctx context.Context) []NoticeLog {
	e.notes.logMu.Lock()
	defer e.notes.logMu.Unlock()
	e.loadNoticeLog(ctx)
	out := make([]NoticeLog, 0, len(e.notes.log))
	for i := len(e.notes.log) - 1; i >= 0; i-- {
		out = append(out, e.notes.log[i])
	}
	return out
}
