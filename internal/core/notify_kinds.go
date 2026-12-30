package core

import (
	"context"
	"slices"
	"strings"
)

// Every notice has a kind, so every one can be muted. Most kinds are ticked
// on Notifications. The ones here aren't: there is nothing to tick, only to
// mute.

// emptyTrigger is a message an app sent with nothing in it to announce.
const emptyTrigger = "empty"

// frontarrKind is what Frontarr sends, to a channel it picks itself.
const frontarrKind = AppKeyPrefix + "frontarr|message"

var (
	emptyInfo    = ArrTriggerInfo{emptyTrigger, "Empty messages", "A message that didn't say what it was about, such as Tautulli's Test button.", 0x8b949e}
	frontarrInfo = ArrTriggerInfo{"message", "Everything it sends", "Each message Frontarr sends through BackTrackarr.", 0x58a6ff}
)

// onlyMuted: a kind that is on until it is muted, whatever is ticked.
func onlyMuted(key string) bool {
	return key == frontarrKind || strings.HasSuffix(key, "|"+emptyTrigger)
}

// kindTrigger describes an app's kind. One the app doesn't list, or from an
// app that isn't set up any more, still has a name.
func (e *Engine) kindTrigger(ctx context.Context, key string) (ArrTriggerInfo, bool) {
	from, id, found := strings.Cut(key, "|")
	switch {
	case !found || from == "" || id == "" || from == "event":
		return ArrTriggerInfo{}, false
	case key == frontarrKind:
		return frontarrInfo, true
	case id == emptyTrigger:
		return emptyInfo, true
	}
	for _, list := range [][]ArrTriggerInfo{e.SenderTriggers(ctx, from), ArrTriggers, tautulliTriggers, plexTriggers} {
		for _, t := range list {
			if t.ID == id {
				return t, true
			}
		}
	}
	return ArrTriggerInfo{}, false
}

// oldKind is the kind of a notice logged before every notice had one.
func oldKind(l NoticeLog, senders []AppSender) string {
	switch {
	case l.Mute != "":
		return l.Mute
	case l.From == "Frontarr":
		return frontarrKind
	case l.Title != emptyTitle && l.Title != tautulliEmptyTitle:
		return ""
	}
	i := slices.IndexFunc(senders, func(a AppSender) bool { return a.Name == l.From })
	if i < 0 {
		return AppKeyPrefix + "other|" + emptyTrigger
	}
	return senders[i].Key() + "|" + emptyTrigger
}
