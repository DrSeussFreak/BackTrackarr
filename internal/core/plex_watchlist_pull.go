package core

import (
	"context"
	"strconv"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Plex watchlist → watchlist: titles put on the owner's Plex watchlist (in
// Plex, Plezy or Frontarr) are added here too. It only reads Plex.
//
//   - The first run adds only titles that were never on the watchlist here,
//     so one removed here on purpose doesn't come back.
//   - After that, a title is added when it first appears on Plex's watchlist.
//   - Titles this app put on Plex's watchlist are left alone.

const (
	plexWatchlistPullEvery = 2 * time.Hour
	plexWatchlistPulledKV  = "plexwl|pulled"
	plexWatchlistSeenKV    = "plexwl|seen|" // Plex key -> when first seen there
)

// RunPlexWatchlistPull reads the Plex watchlist a few minutes after a start
// and then every couple of hours.
func (e *Engine) RunPlexWatchlistPull(ctx context.Context) {
	if e.plex == nil || e.plex.Token == "" {
		return
	}
	t := time.NewTimer(3 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if n, err := e.PullPlexWatchlist(ctx); err != nil {
			e.log.Warn("plex watchlist → watchlist", "err", err)
		} else if n > 0 {
			e.log.Info("plex watchlist → watchlist", "added", n)
		}
		t.Reset(plexWatchlistPullEvery)
	}
}

// PullPlexWatchlist adds the Plex watchlist's new titles here and says how
// many it added.
func (e *Engine) PullPlexWatchlist(ctx context.Context) (int, error) {
	d := plex.NewDiscover(e.plex.Token)
	d.DiscoverURL, d.MetadataURL, d.Every = plexDiscoverURL, plexMetadataURL, plexDiscoverEvery
	items, err := d.Watchlist(ctx)
	if err != nil {
		return 0, err
	}
	first, _ := e.st.GetKV(ctx, plexWatchlistPulledKV)
	added := 0
	now := time.Now().Unix()
	for _, it := range items {
		k := it.Key()
		if k == "" || (it.Type != "movie" && it.Type != "show") {
			continue
		}
		if v, _ := e.st.GetKV(ctx, plexWatchlistSeenKV+k); v != "" {
			continue
		}
		_ = e.st.SetKV(ctx, plexWatchlistSeenKV+k, strconv.FormatInt(now, 10))
		if v, _ := e.st.GetKV(ctx, plexWatchlistSentKV+k); v != "" {
			continue // this app put it there
		}
		if first == "" && e.st.WatchItemListed(ctx, 0, it.Type, it.Title, it.Year) {
			continue
		}
		imdb, tmdb, tvdb := it.IDs()
		if _, ok, err := e.st.AddWatchItem(ctx, store.WatchItem{Kind: it.Type, Title: it.Title, Year: it.Year,
			IMDB: imdb, TMDB: tmdb, TVDB: tvdb, Source: "plex"}); err == nil && ok {
			added++
		}
	}
	return added, e.st.SetKV(ctx, plexWatchlistPulledKV, strconv.FormatInt(now, 10))
}
