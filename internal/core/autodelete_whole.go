package core

import (
	"context"
	"encoding/json"
	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A title can also be set to go as a whole: once every episode of a finished
// show has been watched by everyone assigned, the show itself is removed
// from Sonarr with all of its files. It is one entry on the waiting list
// ("Whole show") with the title's own wait, and can be kept like any file.
//
// It only ever happens when all of these hold:
//   - Sonarr says the show has ended, so no new episode is on its way;
//   - every episode that has aired (specials aside) and every episode that
//     still has a file, specials included, was watched by each person;
//   - Plex agrees for the files that are still there;
//   - nobody is playing it.

// WholeShowItem is what the waiting list and the history call a whole show.
const WholeShowItem = "Whole show"

const episodesToCome = "Every episode so far is watched, but Sonarr lists episodes still to come, so the whole show stays"

// showOverElsewhere is the second opinion: a source other than Sonarr must
// also say the show is over. A var so tests can stand in for it.
var showOverElsewhere = (*Engine).tmdbShowOver

// tmdbShowOver asks TMDB whether a show is finished for good: ended or
// cancelled, not in production, and with no next episode. If TMDB can't be
// asked, or doesn't know the show, the answer is no: a whole show is never
// deleted on Sonarr's word alone.
func (e *Engine) tmdbShowOver(ctx context.Context, r store.DeleteRule) (bool, string) {
	const stays = ", so the whole show stays"
	if e.cfg.TMDBKey == "" {
		return false, "Whether the show is over can't be double-checked without a TMDB key (Settings)" + stays
	}
	id := r.TMDB
	if id == 0 {
		id = e.tmdbFind(ctx, "tv", model.IDs{TVDB: r.TVDB, IMDB: r.IMDB})
	}
	if id == 0 {
		return false, "TMDB doesn't know this show, so whether it is over can't be double-checked" + stays
	}
	var tv struct {
		Status       string          `json:"status"`
		InProduction bool            `json:"in_production"`
		Next         json.RawMessage `json:"next_episode_to_air"`
	}
	if err := e.tmdbDo(ctx, "/tv/"+strconv.Itoa(id), url.Values{}, &tv); err != nil {
		return false, "TMDB couldn't be asked whether the show is over" + stays + " for now"
	}
	switch {
	case tv.Status != "Ended" && tv.Status != "Canceled":
		status := tv.Status
		if status == "" {
			status = "nothing about it ending"
		}
		return false, "Sonarr says the show ended, but TMDB says: " + status + stays
	case tv.InProduction:
		return false, "Sonarr says the show ended, but TMDB lists it as still in production" + stays
	case len(tv.Next) > 0 && string(tv.Next) != "null":
		return false, "Sonarr says the show ended, but TMDB lists another episode to air" + stays
	}
	return true, ""
}

const stillRunning = "Every episode so far is watched, but Sonarr says the show hasn't ended, so the whole show stays for now"

// wholeShowKey identifies a whole show on the waiting list.
func wholeShowKey(instance string, arrID int64) string {
	return "arr|" + instance + "|show|" + strconv.FormatInt(arrID, 10)
}

// wholeSeriesCandidate is the show itself, if it is finished and fully
// watched; a skip if only Sonarr's "ended" is missing; or neither.
func (e *Engine) wholeSeriesCandidate(ctx context.Context, a arrClient, r store.DeleteRule, cutoff int64) (*DeleteCandidate, *DeleteSkip, error) {
	id := strconv.FormatInt(r.ArrID, 10)
	var eps []struct {
		SeasonNumber  int    `json:"seasonNumber"`
		EpisodeNumber int    `json:"episodeNumber"`
		TVDB          int    `json:"tvdbId"`
		HasFile       bool   `json:"hasFile"`
		AirDateUTC    string `json:"airDateUtc"`
	}
	if err := a.do(ctx, http.MethodGet, "/episode", url.Values{"seriesId": {id}}, nil, &eps); err != nil {
		return nil, nil, err
	}
	specials := map[int]store.Special{}
	for _, ep := range eps {
		if ep.SeasonNumber == 0 {
			specials[ep.EpisodeNumber] = store.Special{TVDB: ep.TVDB, Aired: ep.AirDateUTC}
		}
	}
	watches, err := e.st.EpisodeWatches(ctx, r, specials)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	var last int64
	var withFile [][2]int
	needed := 0
	toCome := false // Sonarr lists a regular episode that hasn't aired, dated or not
	for _, ep := range eps {
		aired := false
		if at, err := time.Parse(time.RFC3339, ep.AirDateUTC); err == nil {
			aired = at.Before(now)
		}
		if ep.SeasonNumber > 0 && !aired && !ep.HasFile {
			toCome = true
		}
		// Specials count only while their file is here; an episode that never
		// aired and has no file is nothing anyone could have watched.
		if !ep.HasFile && !(aired && ep.SeasonNumber > 0) {
			continue
		}
		at, ok := allWatched(r.Users, watches[[2]int{ep.SeasonNumber, ep.EpisodeNumber}], cutoff)
		if !ok {
			return nil, nil, nil
		}
		last = max(last, at)
		if ep.SeasonNumber > 0 {
			needed++
		}
		if ep.HasFile {
			withFile = append(withFile, [2]int{ep.SeasonNumber, ep.EpisodeNumber})
		}
	}
	if needed == 0 {
		return nil, nil, nil // nothing to go on: never delete a show on no evidence
	}
	var show struct {
		Status     string `json:"status"`
		Ended      *bool  `json:"ended"`
		NextAiring string `json:"nextAiring"`
		Path       string `json:"path"`
	}
	if err := a.do(ctx, http.MethodGet, "/series/"+id, nil, nil, &show); err != nil {
		return nil, nil, err
	}
	// A whole show goes only when nothing says more could come. Every one
	// of these must agree; any doubt keeps the show.
	if show.Status != "ended" || (show.Ended != nil && !*show.Ended) {
		return nil, &DeleteSkip{r.Title, WholeShowItem, stillRunning}, nil
	}
	if toCome || show.NextAiring != "" {
		return nil, &DeleteSkip{r.Title, WholeShowItem, episodesToCome}, nil
	}
	if ok, why := showOverElsewhere(e, ctx, r); !ok {
		return nil, &DeleteSkip{r.Title, WholeShowItem, why}, nil
	}
	rule := r
	return &DeleteCandidate{Instance: r.Instance, Kind: "series", ArrID: r.ArrID, Title: r.Title, Item: WholeShowItem, Whole: true,
		Users: r.Users, LastWatch: last, Path: show.Path, Key: wholeShowKey(r.Instance, r.ArrID), Tagged: r.Tagged, eps: withFile, rule: &rule}, nil, nil
}

// deleteWholeShow removes the show and its files from Sonarr. It is asked
// once more first: a new episode or a rewatch since the preview stops it.
func (e *Engine) deleteWholeShow(ctx context.Context, a arrClient, c DeleteCandidate) error {
	if c.rule == nil {
		return errShowNotFinished
	}
	again, _, err := e.wholeSeriesCandidate(ctx, a, *c.rule, time.Now().Unix())
	if err != nil {
		return err
	}
	if again == nil {
		return errShowNotFinished
	}
	// The exclusion stops an import list adding the show straight back and
	// downloading it all again. Adding it by hand still works.
	q := url.Values{"deleteFiles": {"true"}, "addImportListExclusion": {"true"}}
	if err := a.do(ctx, http.MethodDelete, "/series/"+strconv.FormatInt(c.ArrID, 10), q, nil, nil); err != nil {
		return err
	}
	_ = e.st.MarkArrItemDeleted(ctx, c.Instance, c.ArrID)
	return nil
}
