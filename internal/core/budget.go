package core

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Title and show pages ask TMDB and Sonarr/Radarr for details. Those answers
// are cached, but the first ask for a title, or any ask while a service is
// slow or down, used to hold the page for as long as the service took (up to
// 20 seconds). Now a page waits at most pageBudget. The ask carries on behind
// it and caches its answer, so the next load has it.
const (
	pageBudget    = 2 * time.Second
	behindTimeout = 20 * time.Second // how long an ask may go on after the page stops waiting
)

// budgeted runs fn and waits for it for at most d. If fn takes longer, the
// zero T is returned and fn finishes on its own, so whatever it caches is
// there for the next page. fn gets a context that outlives the request.
func budgeted[T any](ctx context.Context, d time.Duration, fn func(context.Context) T) T {
	done := make(chan T, 1)
	go func() {
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), behindTimeout)
		defer cancel()
		done <- fn(bctx)
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case v := <-done:
		return v
	case <-t.C:
	case <-ctx.Done():
	}
	var zero T
	return zero
}

// TMDB requests that failed are not repeated for a while: a title TMDB has
// no page for, or TMDB being down, shouldn't cost every page load a request.
const (
	tmdbMissFor  = time.Hour       // TMDB said no (404 and other 4xx)
	tmdbBusyFor  = time.Minute     // rate limited
	tmdbErrorFor = 5 * time.Minute // TMDB or the network failed
	tmdbMissMax  = 5000            // entries before the list is cleared
	arrMissFor   = time.Hour       // Sonarr/Radarr didn't answer for a title
)

type tmdbMisses struct {
	mu    sync.Mutex
	until map[string]time.Time
}

type statusError struct {
	path string
	code int
	text string
}

func (e *statusError) Error() string { return "tmdb " + e.path + ": " + e.text }

// tmdbFailed says whether a TMDB request failed recently, and why.
func (e *Engine) tmdbFailed(key string) error {
	m := &e.tmdbMiss
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.until[key]; ok {
		if time.Now().Before(t) {
			return errors.New("tmdb: failed recently, not asked again yet")
		}
		delete(m.until, key)
	}
	return nil
}

// noteTMDBFailure remembers a failed TMDB request. A request cut short by its
// caller is not held against TMDB.
func (e *Engine) noteTMDBFailure(ctx context.Context, key string, err error) {
	if ctx.Err() != nil {
		return
	}
	d := tmdbErrorFor
	var se *statusError
	if errors.As(err, &se) {
		switch {
		case se.code == http.StatusTooManyRequests:
			d = tmdbBusyFor
		case se.code >= 400 && se.code < 500:
			d = tmdbMissFor
		}
	}
	m := &e.tmdbMiss
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.until == nil || len(m.until) >= tmdbMissMax {
		m.until = map[string]time.Time{}
	}
	m.until[key] = time.Now().Add(d)
}

// tmdbKey names a request for the failure list, without the API key.
func tmdbKey(p, query string) string {
	return strings.TrimSuffix(p+"?"+query, "?")
}
