package sinks

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// ---------- ListenBrainz (https://listenbrainz.readthedocs.io/en/latest/users/api/core.html) ----------

// ListenBrainz scrobbles music plays. Movies and TV are never sent to it.
type ListenBrainz struct {
	BaseURL string
	Token   string

	mu   sync.Mutex
	user string // from validate-token, for finding listens to delete
}

func (l *ListenBrainz) Name() string                   { return "listenbrainz" }
func (l *ListenBrainz) Label() string                  { return "ListenBrainz" }
func (l *ListenBrainz) Kind() string                   { return "listenbrainz" }
func (l *ListenBrainz) Configured() bool               { return l.Token != "" }
func (l *ListenBrainz) Ready(ctx context.Context) bool { return l.Configured() }

// Takes is true only for music.
func (l *ListenBrainz) Takes(kind string) bool { return kind == model.Track }

// CanSend needs an artist and a track name, the two required fields.
func (l *ListenBrainz) CanSend(m model.Media) bool {
	return m.Kind == model.Track && strings.TrimSpace(m.ShowTitle) != "" && strings.TrimSpace(m.Title) != ""
}

// lbMaxBatch is ListenBrainz's MAX_LISTENS_PER_REQUEST.
const lbMaxBatch = 1000

// lbMinTime is LISTEN_MINIMUM_TS: listens before it are refused.
var lbMinTime = time.Unix(1033430400, 0)

func (l *ListenBrainz) headers() map[string]string {
	// ListenBrainz asks for a User-Agent with a way to reach the project.
	return map[string]string{"Authorization": "Token " + l.Token,
		"User-Agent": UserAgent + " ( https://github.com/DrSeussFreak/BackTrackarr )"}
}

func lbListen(ev model.Event, at bool) M {
	m := ev.Media
	info := M{"submission_client": "BackTrackarr", "submission_client_version": model.Version}
	if ev.Player != "" {
		info["media_player"] = ev.Player
	}
	if m.DurationS > 0 {
		info["duration_ms"] = m.DurationS * 1000
	}
	if m.IDs.MBID != "" {
		info["recording_mbid"] = m.IDs.MBID
	}
	if m.Episode > 0 {
		info["tracknumber"] = strconv.Itoa(m.Episode)
	}
	meta := M{"artist_name": m.ShowTitle, "track_name": m.Title, "additional_info": info}
	if m.Album != "" {
		meta["release_name"] = m.Album
	}
	out := M{"track_metadata": meta}
	if at {
		out["listened_at"] = ev.At.Unix()
	}
	return out
}

func (l *ListenBrainz) submit(ctx context.Context, typ string, listens []M) error {
	return doJSON(ctx, "POST", l.BaseURL+"/1/submit-listens", l.headers(), M{"listen_type": typ, "payload": listens}, nil)
}

func (l *ListenBrainz) Send(ctx context.Context, ev model.Event) error {
	if !l.CanSend(ev.Media) {
		return nil
	}
	switch ev.Action {
	case model.ActStart:
		return l.submit(ctx, "playing_now", []M{lbListen(ev, false)})
	case model.ActWatched:
		if ev.At.Before(lbMinTime) {
			return nil
		}
		typ := "import"
		if fresh(ev) {
			typ = "single"
		}
		return l.submit(ctx, typ, []M{lbListen(ev, true)})
	}
	return nil // pause, stop and ratings have no ListenBrainz equivalent
}

// SendHistory imports past listens, up to 1,000 per request.
func (l *ListenBrainz) SendHistory(ctx context.Context, evs []model.Event) error {
	var batch []M
	for _, ev := range evs {
		if l.CanSend(ev.Media) && !ev.At.Before(lbMinTime) {
			batch = append(batch, lbListen(ev, true))
		}
	}
	for len(batch) > 0 {
		k := min(len(batch), lbMaxBatch)
		if err := l.submit(ctx, "import", batch[:k]); err != nil {
			return err
		}
		batch = batch[k:]
	}
	return nil
}

// userName asks ListenBrainz whose token this is.
func (l *ListenBrainz) userName(ctx context.Context) (string, error) {
	l.mu.Lock()
	u := l.user
	l.mu.Unlock()
	if u != "" {
		return u, nil
	}
	var res struct {
		Valid    bool   `json:"valid"`
		UserName string `json:"user_name"`
	}
	if err := doJSON(ctx, "GET", l.BaseURL+"/1/validate-token", l.headers(), nil, &res); err != nil {
		return "", err
	}
	if !res.Valid || res.UserName == "" {
		return "", Permanent(errors.New("ListenBrainz says the token isn't valid"))
	}
	l.mu.Lock()
	l.user = res.UserName
	l.mu.Unlock()
	return res.UserName, nil
}

// RemoveHistory deletes these listens. Each one is found by reading the
// listens just before its time, matched by time and track name, and deleted
// by its recording_msid. ListenBrainz applies deletions within the hour.
func (l *ListenBrainz) RemoveHistory(ctx context.Context, evs []model.Event) error {
	user, err := l.userName(ctx)
	if err != nil {
		return err
	}
	for _, ev := range evs {
		if !l.CanSend(ev.Media) {
			continue
		}
		at := ev.At.Unix()
		q := url.Values{"max_ts": {strconv.FormatInt(at+1, 10)}, "count": {"25"}}
		var res struct {
			Payload struct {
				Listens []struct {
					ListenedAt    int64  `json:"listened_at"`
					RecordingMSID string `json:"recording_msid"`
					TrackMetadata struct {
						TrackName string `json:"track_name"`
					} `json:"track_metadata"`
				} `json:"listens"`
			} `json:"payload"`
		}
		if err := doJSON(ctx, "GET", l.BaseURL+"/1/user/"+url.PathEscape(user)+"/listens?"+q.Encode(), l.headers(), nil, &res); err != nil {
			return err
		}
		for _, li := range res.Payload.Listens {
			if li.ListenedAt != at || li.RecordingMSID == "" || !strings.EqualFold(li.TrackMetadata.TrackName, ev.Media.Title) {
				continue
			}
			if err := doJSON(ctx, "POST", l.BaseURL+"/1/delete-listen", l.headers(),
				M{"listened_at": li.ListenedAt, "recording_msid": li.RecordingMSID}, nil); err != nil {
				return err
			}
			break
		}
	}
	return nil
}
