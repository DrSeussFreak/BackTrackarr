package core

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// Muting one kind of notice from the list of latest notices: the same switch
// as unticking it further down the page, one press away from the notice
// that was too much.

// MuteInfo says what a notice's Mute button would switch, and whether that
// kind is off now. ok is false for a notice that can't be muted this way.
func (e *Engine) MuteInfo(ctx context.Context, mute string) (label string, muted, ok bool) {
	kind, id, found := strings.Cut(mute, "|")
	if !found || kind == "" || id == "" {
		return "", false, false
	}
	set := e.NotifySettings(ctx)
	if kind == "event" {
		for _, ev := range NotifyEvents {
			if ev.ID == id {
				return ev.Label, set.Muted[mute] || !set.discordWants(mute) && !set.elsewhere(mute), true
			}
		}
		return "", false, false
	}
	for _, t := range e.SenderTriggers(ctx, kind) {
		if t.ID == id {
			return t.Label, set.Muted[mute] || !set.discordWants(mute) && !set.elsewhere(mute), true
		}
	}
	return "", false, false
}

// KindMuted says whether a kind is off everywhere, so its notices are not
// shown at all.
func (e *Engine) KindMuted(ctx context.Context, mute string) bool {
	_, muted, _ := e.MuteInfo(ctx, mute)
	return muted
}

// SetMuted turns one kind of notice off, or back on, together with its
// partner (see KindPartner): muting "Health problem" mutes "Health restored".
func (e *Engine) SetMuted(ctx context.Context, mute string, muted bool) error {
	if _, _, ok := e.MuteInfo(ctx, mute); !ok {
		return errors.New("that kind of notice is unknown")
	}
	set := e.NotifySettings(ctx)
	keys := e.withPartner(ctx, mute)
	wasMuted := e.KindMuted(ctx, mute)
	for _, key := range keys {
		setMutedIn(&set, key, muted)
	}
	if err := e.SetNotifySettings(ctx, set); err != nil {
		return err
	}
	if wasMuted && !muted {
		e.dismissUnsent(ctx, keys)
	}
	return nil
}

// dismissUnsent clears what came in while these kinds were muted, so turning
// one back on doesn't bring it all up.
func (e *Engine) dismissUnsent(ctx context.Context, keys []string) {
	e.notes.logMu.Lock()
	defer e.notes.logMu.Unlock()
	e.loadNoticeLog(ctx)
	changed := false
	for i := range e.notes.log {
		if l := &e.notes.log[i]; l.Status == "not sent" && !l.Dismissed && slices.Contains(keys, l.Mute) {
			l.Dismissed, changed = true, true
		}
	}
	if changed {
		e.saveNoticeLog(ctx)
	}
}

// elsewhere: some connection sends this kind.
func (s NotifySettings) elsewhere(key string) bool {
	return slices.ContainsFunc(s.Connections, func(c NotifyConnection) bool { return !c.library() && c.wants(s, key) })
}

func setMutedIn(set *NotifySettings, mute string, muted bool) {
	if muted {
		if set.Muted == nil {
			set.Muted = map[string]bool{}
		}
		set.Muted[mute] = true
	} else {
		delete(set.Muted, mute)
		for i, c := range set.Connections { // back on means here, at least
			if c.Kind == ConnHere && c.Send == SendPick {
				kinds := map[string]bool{mute: true}
				for k, v := range c.Kinds {
					kinds[k] = kinds[k] || v
				}
				set.Connections[i].Kinds = kinds
			}
		}
	}
	kind, id, _ := strings.Cut(mute, "|")
	if kind == "event" {
		if set.Rules == nil {
			set.Rules = map[string]NotifyRule{}
		}
		r := set.Rules[id]
		r.On = !muted
		set.Rules[id] = r
		return
	}
	if set.Arr == nil {
		set.Arr = map[string]ArrNotify{}
	}
	a := set.Arr[kind]
	if a.Triggers == nil {
		a.Triggers = map[string]ArrTriggerRule{}
	}
	tr := a.Triggers[id]
	tr.Off = muted
	a.Triggers[id] = tr // saved even when on, so a kind that is quiet by default stays on
	set.Arr[kind] = a
}
