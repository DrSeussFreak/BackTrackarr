package core

import (
	"context"
	"sync"
)

// noticeLook holds the notification settings for one page. A page of notices
// asks about each notice's kind, and reading the settings again for every one
// made the Notification center take ten seconds.
type noticeLook struct {
	settings func() NotifySettings
	senders  func() []AppSender
	quiet    func() map[string]KindQuiet
}

type noticeLookKey struct{}

func lookOf(ctx context.Context) *noticeLook {
	l, _ := ctx.Value(noticeLookKey{}).(*noticeLook)
	return l
}

// NoticeLook returns a context that reads the notification settings once, and
// only if they are needed. It is for showing a page: what is read through it
// must not be changed, and a change isn't seen through it.
func (e *Engine) NoticeLook(ctx context.Context) context.Context {
	if lookOf(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, noticeLookKey{}, &noticeLook{
		settings: sync.OnceValue(func() NotifySettings { return e.NotifySettings(ctx) }),
		senders:  sync.OnceValue(func() []AppSender { return e.AppSenders(ctx) }),
		quiet:    sync.OnceValue(func() map[string]KindQuiet { return e.quietKinds(ctx) }),
	})
}
