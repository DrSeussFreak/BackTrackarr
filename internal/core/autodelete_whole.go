package core

import (
	"context"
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
		HasFile       bool   `json:"hasFile"`
		AirDateUTC    string `json:"airDateUtc"`
	}
	if err := a.do(ctx, http.MethodGet, "/episode", url.Values{"seriesId": {id}}, nil, &eps); err != nil {
		return nil, nil, err
	}
	watches, err := e.st.EpisodeWatches(ctx, r)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	var last int64
	var withFile [][2]int
	needed := 0
	for _, ep := range eps {
		aired := false
		if at, err := time.Parse(time.RFC3339, ep.AirDateUTC); err == nil {
			aired = at.Before(now)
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
		Status string `json:"status"`
		Path   string `json:"path"`
	}
	if err := a.do(ctx, http.MethodGet, "/series/"+id, nil, nil, &show); err != nil {
		return nil, nil, err
	}
	if show.Status != "ended" {
		return nil, &DeleteSkip{r.Title, WholeShowItem, stillRunning}, nil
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
