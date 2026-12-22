package core

import (
	"context"
	"strings"
)

// Kinds of notice that come in pairs: one says something went wrong, the
// other that it came right. Muting, pausing or posting one silently does the
// same to the other, and turning one back on turns both back on, so a
// "Health restored" never turns up on its own for a problem nobody heard of.
//
// Scope "" is every app whose kinds include both: Sonarr, Radarr, Whisparr,
// Lidarr, Readarr and Prowlarr all have "Health problem" and "Health
// restored". Plex going down and coming back is already one kind in
// Tautulli ("Plex down or back up"), so it needs no pair.
var kindPairs = []struct{ scope, a, b string }{
	{"", "health", "health_ok"},
	{AppKeyPrefix + "tautulli", "play", "stop"}, // started playing / stopped, paused or resumed
}

// KindPartner is the kind paired with key, when that app has both.
func (e *Engine) KindPartner(ctx context.Context, key string) (string, bool) {
	from, id, ok := strings.Cut(key, "|")
	if !ok || from == "event" {
		return "", false
	}
	for _, p := range kindPairs {
		if p.scope != "" && p.scope != from {
			continue
		}
		other := ""
		switch id {
		case p.a:
			other = p.b
		case p.b:
			other = p.a
		default:
			continue
		}
		for _, t := range e.SenderTriggers(ctx, from) {
			if t.ID == other {
				return from + "|" + other, true
			}
		}
	}
	return "", false
}

// withPartner is key and, when it has one, its partner.
func (e *Engine) withPartner(ctx context.Context, key string) []string {
	if p, ok := e.KindPartner(ctx, key); ok {
		return []string{key, p}
	}
	return []string{key}
}
