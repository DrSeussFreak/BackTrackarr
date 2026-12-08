package sinks

import (
	"context"
	"math"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// ---------- AniList (https://docs.anilist.co) ----------

// AniList moves your anime list's progress forward as you watch. It never
// lowers progress for an older play, and a removal only takes back the last
// episode counted (or the whole entry for a movie). The token is a year-long
// access token from AniList's pin page, pasted into Settings.
type AniList struct {
	BaseURL string
	Token   string
	st      *store.Store
}

func (a *AniList) Name() string                   { return "anilist" }
func (a *AniList) Label() string                  { return "AniList" }
func (a *AniList) Kind() string                   { return "anilist" }
func (a *AniList) Configured() bool               { return a.Token != "" }
func (a *AniList) Ready(ctx context.Context) bool { return a.Configured() }

// CanSend: movies and numbered episodes with a title to search by.
func (a *AniList) CanSend(m model.Media) bool { return animeCanSend(m) }

// RemovesWholeItem is true: AniList keeps progress, not dated plays.
func (a *AniList) RemovesWholeItem() bool { return true }

type aniEntry struct {
	ID       int    `json:"id"`
	Progress int    `json:"progress"`
	Status   string `json:"status"`
}

const aniEntryQuery = `query ($id: Int) { Media(id: $id) { id episodes mediaListEntry { id progress status } } }`

// entry reads your list entry for this anime, or nil.
func (a *AniList) entry(ctx context.Context, id int) (*aniEntry, error) {
	var res struct {
		Media struct {
			MediaListEntry *aniEntry `json:"mediaListEntry"`
		} `json:"Media"`
	}
	if err := gql(ctx, a.BaseURL, a.Token, aniEntryQuery, M{"id": id}, &res); err != nil {
		return nil, err
	}
	return res.Media.MediaListEntry, nil
}

const aniSave = `mutation ($mediaId: Int, $status: MediaListStatus, $progress: Int, $scoreRaw: Int, $completedAt: FuzzyDateInput) {
  SaveMediaListEntry(mediaId: $mediaId, status: $status, progress: $progress, scoreRaw: $scoreRaw, completedAt: $completedAt) { id progress status }
}`

const aniDelete = `mutation ($id: Int) { DeleteMediaListEntry(id: $id) { deleted } }`

func fuzzyDate(p animePlay) M {
	t := p.at.Local()
	return M{"year": t.Year(), "month": int(t.Month()), "day": t.Day()}
}

// apply moves one entry forward to this play, if it isn't there already.
func (a *AniList) apply(ctx context.Context, p animePlay) error {
	cur, err := a.entry(ctx, p.match.AniList)
	if err != nil {
		return err
	}
	if cur != nil && (cur.Status == "COMPLETED" || cur.Progress >= p.ep) {
		return nil // already at or past this point
	}
	vars := M{"mediaId": p.match.AniList, "progress": p.ep, "status": "CURRENT"}
	if p.finished() {
		vars["status"] = "COMPLETED"
		vars["completedAt"] = fuzzyDate(p)
	}
	return gql(ctx, a.BaseURL, a.Token, aniSave, vars, nil)
}

func (a *AniList) Send(ctx context.Context, ev model.Event) error {
	switch ev.Action {
	case model.ActWatched:
		return a.SendHistory(ctx, []model.Event{ev})
	case model.ActRate:
		// Only a movie's rating is the whole entry's rating.
		if ev.Media.Kind != model.Movie || ev.Rating < 1 {
			return nil
		}
		hit, err := matchAnime(ctx, a.st, aniListAPIOr(a.BaseURL), ev.Media)
		if err != nil || hit == nil {
			return err
		}
		score := int(math.Round(math.Min(ev.Rating, 10) * 10))
		return gql(ctx, a.BaseURL, a.Token, aniSave, M{"mediaId": hit.AniList, "scoreRaw": score}, nil)
	}
	return nil
}

func (a *AniList) SendHistory(ctx context.Context, evs []model.Event) error {
	plays, err := animeBatch(ctx, a.st, aniListAPIOr(a.BaseURL), evs)
	if err != nil {
		return err
	}
	for _, p := range plays {
		if err := a.apply(ctx, p); err != nil {
			return err
		}
	}
	return nil
}

// RemoveHistory takes back a removed title. It is only sent once nothing of
// that episode or movie is left here. Progress goes back one only when the
// removed episode is the last one counted; a movie's entry is deleted.
func (a *AniList) RemoveHistory(ctx context.Context, evs []model.Event) error {
	for _, ev := range evs {
		if !animeCanSend(ev.Media) {
			continue
		}
		hit, err := matchAnime(ctx, a.st, aniListAPIOr(a.BaseURL), ev.Media)
		if err != nil {
			return err
		}
		if hit == nil {
			continue
		}
		cur, err := a.entry(ctx, hit.AniList)
		if err != nil {
			return err
		}
		ep := animeEpisode(ev.Media)
		if cur == nil || cur.Progress != ep && ev.Media.Kind != model.Movie {
			continue
		}
		if ev.Media.Kind == model.Movie || ep <= 1 {
			if err := gql(ctx, a.BaseURL, a.Token, aniDelete, M{"id": cur.ID}, nil); err != nil {
				return err
			}
			continue
		}
		if err := gql(ctx, a.BaseURL, a.Token, aniSave, M{"mediaId": hit.AniList, "progress": ep - 1, "status": "CURRENT"}, nil); err != nil {
			return err
		}
	}
	return nil
}

// aniListAPIOr is where titles are looked up: the configured address, or
// AniList's own.
func aniListAPIOr(base string) string {
	if base != "" {
		return base
	}
	return aniListAPI
}
