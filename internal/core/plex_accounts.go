package core

import (
	"context"
	"errors"
	"sync"
	"time"
)

// The server's account names change rarely, but defaultUser and the People
// page asked Plex for them on most pages. They are kept for an hour and
// refreshed behind the page after that. This only reads from Plex.
const (
	accountsFor     = time.Hour
	accountsFailFor = time.Minute // after a failed ask, before asking again
	accountsWait    = 5 * time.Second
)

type accountsCache struct {
	mu     sync.Mutex
	acc    map[string]string
	at     time.Time // when acc was read
	failAt time.Time
	busy   bool
}

var errNoPlex = errors.New("no Plex server is set up")

// plexAccounts returns the Plex server's account names by account id. The
// map is shared: callers must not change it.
func (e *Engine) plexAccounts(ctx context.Context) (map[string]string, error) {
	if e.plex == nil {
		return nil, errNoPlex
	}
	c := &e.accounts
	c.mu.Lock()
	if c.acc != nil {
		acc := c.acc
		if time.Since(c.at) >= accountsFor && !c.busy && time.Since(c.failAt) >= accountsFailFor {
			c.busy = true
			go func() {
				ctx, cancel := context.WithTimeout(e.ctx, accountsWait)
				defer cancel()
				_, _ = e.fetchAccounts(ctx)
			}()
		}
		c.mu.Unlock()
		return acc, nil
	}
	if time.Since(c.failAt) < accountsFailFor {
		c.mu.Unlock()
		return nil, errors.New("plex didn't answer a moment ago")
	}
	c.busy = true
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, accountsWait)
	defer cancel()
	return e.fetchAccounts(ctx)
}

func (e *Engine) fetchAccounts(ctx context.Context) (map[string]string, error) {
	acc, err := e.plex.Accounts(ctx)
	c := &e.accounts
	c.mu.Lock()
	defer c.mu.Unlock()
	c.busy = false
	if err != nil {
		c.failAt = time.Now()
		return c.acc, err
	}
	c.acc, c.at = acc, time.Now()
	return acc, nil
}
