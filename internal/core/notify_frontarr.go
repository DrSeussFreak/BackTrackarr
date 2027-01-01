package core

import (
	"context"
	"slices"
)

// Frontarr keeps its own notifications to itself while BackTrackarr sends
// them. These say when it may, and take over what only Frontarr sees.

// NotifiesHere: do notices reach BackTrackarr itself, its center and app?
func (s NotifySettings) NotifiesHere() bool {
	return slices.ContainsFunc(s.Connections, func(c NotifyConnection) bool { return c.Kind == ConnHere && c.On })
}

// Notifies: do notices go anywhere at all?
func (s NotifySettings) Notifies() bool {
	return len(s.Channels) > 0 || slices.ContainsFunc(s.Connections, func(c NotifyConnection) bool { return c.On })
}

// TakeRecording announces a recording Frontarr saw end. false: nothing here
// would announce it and nobody chose that, so Frontarr should.
func (e *Engine) TakeRecording(ctx context.Context, n Notice) bool {
	set, key := e.NotifySettings(ctx), "event|"+n.Event
	if !set.Muted[key] && !set.NotifiesHere() && !set.discordWants(key) && !set.elsewhere(key) {
		return false
	}
	e.Notify(n)
	return true
}
