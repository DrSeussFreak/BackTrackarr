package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// removeAction is the outbox action that takes plays off a service.
const removeAction = "remove"

// removeBatch is the most plays in one queued removal.
const removeBatch = 100

// RemovePlays removes plays from history (remembering them, so imports
// don't add them back) and queues their removal from every connected
// service that keeps watch history and would have been sent them. Plex is
// never changed. It returns how many plays were removed here and the
// services they are being removed from.
func (e *Engine) RemovePlays(ctx context.Context, ids []int64) (int, []string, error) {
	rows, err := e.st.PlaysByID(ctx, ids)
	if err != nil {
		return 0, nil, err
	}
	evs := e.playEvents(ctx, rows)
	n, err := e.st.DeletePlays(ctx, ids)
	if err != nil {
		return n, nil, err
	}
	services, err := e.queueRemovals(ctx, evs)
	if err != nil {
		return n, services, fmt.Errorf("removed here, but couldn't queue the removal for other services: %w", err)
	}
	return n, services, nil
}

// playEvents turns stored plays into the events that were sent for them.
func (e *Engine) playEvents(ctx context.Context, rows []store.PlayRow) []model.Event {
	if len(rows) == 0 {
		return nil
	}
	owner := e.plexOwnerName(ctx)
	evs := make([]model.Event, 0, len(rows))
	for _, r := range rows {
		evs = append(evs, model.Event{Action: "removed", Media: r.Media, User: r.User,
			Owner: owner == "" || strings.EqualFold(owner, r.User), At: time.Unix(r.WatchedAt, 0),
			Source: r.Source, Player: r.Player, Private: r.Private, Progress: 100})
	}
	return evs
}

// removers lists the ready services that would take these plays off their
// history: the same rules as sending them (not private, a person whose plays
// are sent, a kind of title the service takes).
func (e *Engine) removers(ctx context.Context, evs []model.Event) []sinks.Sink {
	var out []sinks.Sink
	for _, s := range e.sinks {
		if _, ok := s.(sinks.HistoryRemover); !ok || !s.Ready(ctx) {
			continue
		}
		for _, ev := range evs {
			if e.allowed(ev) && accepts(s, ev.Media.Kind) {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

// queueRemovals queues, per service, the plays it should remove, in
// batches, and returns the labels of the services that got any.
func (e *Engine) queueRemovals(ctx context.Context, evs []model.Event) ([]string, error) {
	if len(evs) == 0 {
		return nil, nil
	}
	left := map[int]bool{} // plays whose title the person still has a play of
	for i, ev := range evs {
		left[i] = e.st.HasPlayOf(ctx, ev.User, ev.Media)
	}
	var queued []string
	for _, s := range e.removers(ctx, evs) {
		whole := false
		if w, ok := s.(sinks.WholeItemRemover); ok {
			whole = w.RemovesWholeItem()
		}
		var batch []model.Event
		for i, ev := range evs {
			if !e.allowed(ev) || !accepts(s, ev.Media.Kind) {
				continue
			}
			if whole && left[i] {
				continue // the service can only unmark the whole title, which is still watched here
			}
			batch = append(batch, ev)
		}
		for len(batch) > 0 {
			k := min(len(batch), removeBatch)
			if err := e.st.Enqueue(ctx, s.Name(), removeAction, batch[:k]); err != nil {
				return queued, err
			}
			if len(queued) == 0 || queued[len(queued)-1] != s.Label() {
				queued = append(queued, s.Label())
			}
			batch = batch[k:]
		}
	}
	if len(queued) > 0 {
		e.Wake()
	}
	return queued, nil
}

// removalNote says where removed plays will also be removed, or why nowhere.
func (e *Engine) removalNote(ctx context.Context, evs []model.Event) (services []string, notSent string) {
	if len(evs) == 0 {
		return nil, ""
	}
	shared := false
	for _, ev := range evs {
		if !ev.Private {
			shared = true
			break
		}
	}
	allowed := false
	for _, ev := range evs {
		if e.allowed(ev) {
			allowed = true
			break
		}
	}
	switch {
	case !shared:
		return nil, "These are from a private library, so no other service has them."
	case !allowed:
		return nil, e.PersonName(ctx, evs[0].User) + "'s plays aren't sent to other services, so there is nothing to remove there."
	}
	for _, s := range e.removers(ctx, evs) {
		services = append(services, s.Label())
	}
	if len(services) > 0 {
		return services, ""
	}
	for _, s := range e.sinks {
		if s.Ready(ctx) {
			return nil, "The connected services can't have plays removed, so they keep their copy."
		}
	}
	return nil, "No other service is connected."
}
