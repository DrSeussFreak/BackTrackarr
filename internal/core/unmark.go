package core

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// UnmarkPlan is what Mark as unwatched would remove, shown before it runs.
// It changes BackTrackarr's own history and takes the same plays off the
// connected services that keep watch history. Plex is never changed.
type UnmarkPlan struct {
	Title    string
	User     string
	Plays    int // plays that will be removed
	Items    int // movies or episodes they belong to
	First    string
	Last     string
	Services []string // services the plays will also be removed from
	NotSent  string   // why they won't be removed anywhere else, when Services is empty
	ids      []int64
}

// PlanUnmark works out which of one person's plays Mark as unwatched would
// remove: a movie's, an episode's, a season's or a whole show's. It changes
// nothing.
func (e *Engine) PlanUnmark(ctx context.Context, req MarkRequest) (*UnmarkPlan, error) {
	if req.User == "" {
		return nil, errors.New("choose whose history to change first")
	}
	sel := store.PlaySel{User: req.User, Season: -1, Episode: -1}
	plan := &UnmarkPlan{User: req.User}
	switch req.Kind {
	case "movie", "episode":
		m, err := e.st.GetMedia(ctx, req.MediaID)
		if err != nil {
			return nil, errors.New("that title is no longer here")
		}
		plan.Title = m.Display()
		if m.Kind == model.Episode && m.ShowTitle != "" {
			// The same episode can be recorded under more than one entry.
			sel.Show, sel.Season, sel.Episode = m.ShowTitle, m.Season, m.Episode
		} else {
			sel.MediaID = m.ID
		}
	case "season", "show":
		if req.Show == "" {
			return nil, errors.New("no show was named")
		}
		sel.Show = req.Show
		plan.Title = req.Show
		if req.Kind == "season" {
			sel.Season = req.Season
			plan.Title = fmt.Sprintf("%s, season %d", req.Show, req.Season)
			if req.Episode > 0 {
				sel.Episode = req.Episode
				plan.Title = fmt.Sprintf("%s · S%02dE%02d", req.Show, req.Season, req.Episode)
			}
		}
	default:
		return nil, errors.New("nothing was chosen")
	}
	rows, err := e.st.SelectPlays(ctx, sel)
	if err != nil {
		return nil, err
	}
	items := map[string]bool{}
	for i, p := range rows {
		plan.ids = append(plan.ids, p.ID)
		label := p.Media.Display()
		items[label] = true
		if i == 0 {
			plan.First = label
		}
		plan.Last = label
	}
	plan.Plays, plan.Items = len(rows), len(items)
	plan.Services, plan.NotSent = e.removalNote(ctx, e.playEvents(ctx, rows))
	return plan, nil
}

// Unmark removes the plays PlanUnmark found from the person's history, and
// from the services in plan.Services. They are remembered, so a later import
// or scan doesn't add them back; marking the title watched again still works.
func (e *Engine) Unmark(ctx context.Context, req MarkRequest) (string, error) {
	plan, err := e.PlanUnmark(ctx, req)
	if err != nil {
		return "", err
	}
	if plan.Plays == 0 {
		return "Nothing to remove: " + plan.Title + " isn't in " + e.PersonName(ctx, plan.User) + "'s history.", nil
	}
	n, services, err := e.RemovePlays(ctx, plan.ids)
	if err != nil {
		return "", err
	}
	what := "1 play"
	if n != 1 {
		what = fmt.Sprintf("%d plays", n)
	}
	msg := fmt.Sprintf("Marked %s as unwatched: removed %s from %s's history.", plan.Title, what, e.PersonName(ctx, plan.User))
	if len(services) > 0 {
		msg += " Also removing it from " + strings.Join(services, ", ") + "."
	}
	return msg, nil
}
