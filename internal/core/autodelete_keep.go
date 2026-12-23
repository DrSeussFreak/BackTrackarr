package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// What auto-delete always keeps, whatever has been watched: a show's newest
// episodes (its rule's KeepLast), and, when switched on, anything in a video
// playlist someone made. Both only ever hold files back.

func laterEpisode(a, b [2]int) bool { return a[0] > b[0] || (a[0] == b[0] && a[1] > b[1]) }

// newestFiles picks the n files with the newest episodes. Specials aren't in
// files, so they are never counted as newest.
func newestFiles(files map[int64][2]int, n int) map[int64]bool {
	out := map[int64]bool{}
	if n <= 0 {
		return out
	}
	ids := make([]int64, 0, len(files))
	for id := range files {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(x, y int64) int {
		if laterEpisode(files[x], files[y]) {
			return -1
		}
		if laterEpisode(files[y], files[x]) {
			return 1
		}
		return 0
	})
	for _, id := range ids[:min(n, len(ids))] {
		out[id] = true
	}
	return out
}

// listedItems is what is in the playlists: each item's key and file name,
// with the playlist's name.
type listedItems struct{ keys, files map[string]string }

var listedCache struct {
	sync.Mutex
	at time.Time
	of *Engine
	l  *listedItems
}

// inPlaylists reads everyone's video playlists from Plex, at most once a
// minute. Smart ones fill themselves, so they say nothing about keeping.
func (e *Engine) inPlaylists(ctx context.Context) (*listedItems, error) {
	listedCache.Lock()
	defer listedCache.Unlock()
	if listedCache.of == e && listedCache.l != nil && time.Since(listedCache.at) < time.Minute {
		return listedCache.l, nil
	}
	users, err := e.PlexUsers(ctx)
	if err != nil {
		return nil, fmt.Errorf("Plex couldn't be reached")
	}
	out := &listedItems{keys: map[string]string{}, files: map[string]string{}}
	for _, u := range users {
		raws, err := u.Client.Playlists(ctx)
		if err != nil {
			return nil, fmt.Errorf("%s's playlists couldn't be read", u.Name)
		}
		for _, raw := range raws {
			var p struct {
				RatingKey string          `json:"ratingKey"`
				Title     string          `json:"title"`
				Type      string          `json:"playlistType"`
				Smart     json.RawMessage `json:"smart"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, fmt.Errorf("%s's playlists couldn't be read", u.Name)
			}
			if smart := strings.Trim(string(p.Smart), `"`); p.Type != "video" || smart == "true" || smart == "1" {
				continue
			}
			items, err := u.Client.ListItems(ctx, "playlist", p.RatingKey)
			if err != nil {
				return nil, fmt.Errorf("the playlist %q couldn't be read", p.Title)
			}
			for _, it := range items {
				out.keys[it.RatingKey] = p.Title
				for _, f := range it.Files() {
					out.files[strings.ToLower(fileName(f))] = p.Title
				}
			}
		}
	}
	listedCache.at, listedCache.of, listedCache.l = time.Now(), e, out
	return out, nil
}

// holdListed takes out what is in a playlist. When that can't be found out,
// everything is held.
func (e *Engine) holdListed(ctx context.Context, r store.DeleteRule, found []DeleteCandidate) ([]DeleteCandidate, []DeleteSkip) {
	if e.plex == nil || len(found) == 0 {
		return found, nil // no Plex, so no playlists
	}
	hold := func(why string) ([]DeleteCandidate, []DeleteSkip) {
		var out []DeleteSkip
		for _, c := range found {
			out = append(out, DeleteSkip{c.Title, c.Item, why})
		}
		return nil, out
	}
	listed, err := e.inPlaylists(ctx)
	if err != nil {
		return hold("What is in a playlist is kept, but " + err.Error() + ", so it stays for now")
	}
	keys := map[[2]int][]string{}
	if r.Kind != "" {
		if keys, err = e.st.PlexKeysForRule(ctx, r); err != nil {
			return hold("What is in a playlist is kept, but the Plex archive couldn't be read, so it stays for now")
		}
	}
	var ok []DeleteCandidate
	var held []DeleteSkip
	for _, c := range found {
		in, yes := "", false
		if c.PlexKey != "" {
			in, yes = listed.keys[c.PlexKey]
		}
		if !yes && c.Path != "" {
			in, yes = listed.files[strings.ToLower(fileName(c.Path))]
		}
		for _, ep := range c.eps {
			for _, k := range keys[ep] {
				if !yes {
					in, yes = listed.keys[k]
				}
			}
		}
		if yes {
			held = append(held, DeleteSkip{c.Title, c.Item, "It's in the playlist “" + in + "”"})
			continue
		}
		ok = append(ok, c)
	}
	return ok, held
}

// TitleWaiting lists one title's files that will be deleted, each with when
// (DueAt), after the same checks as the run itself. Kept ones aren't in it.
// It changes nothing.
func (e *Engine) TitleWaiting(ctx context.Context, r store.DeleteRule) ([]DeleteCandidate, error) {
	if !r.Enabled || len(r.Users) == 0 {
		return nil, nil
	}
	a, err := e.arr(r.Instance)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	var found []DeleteCandidate
	if r.Kind == "series" {
		found, err = e.seriesCandidates(ctx, a, r, now)
	} else {
		found, err = e.movieCandidates(ctx, a, r, now)
	}
	if err != nil {
		return nil, err
	}
	found, _ = e.plexConfirms(ctx, r, found)
	if e.AutoDeleteOptions(ctx).KeepInPlaylists {
		found, _ = e.holdListed(ctx, r, found)
	}
	pending, err := e.st.PendingDeletes(ctx)
	if err != nil {
		return nil, err
	}
	out := found[:0]
	for _, c := range found {
		c.Key = fmt.Sprintf("arr|%s|%s|%d", r.Instance, r.Kind, c.FileID)
		c.DueAt = c.LastWatch + int64(r.GraceMinutes)*60
		if p, ok := pending[c.Key]; ok {
			if p.Kept {
				continue
			}
			c.DueAt = p.DueAt
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(x, y DeleteCandidate) int { return strings.Compare(x.Item, y.Item) })
	return out, nil
}
