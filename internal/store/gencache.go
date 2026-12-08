package store

import (
	"context"
	"sync"
	"time"
)

// genCache keeps an answer that takes reading every play to work out, such as
// how many plays each person has. It is kept until plays change. After that a
// quick answer is simply worked out again. A slow one is not: the caller gets
// the answer already held, and the new one is worked out behind it, so on a
// long history a new play never makes the next page wait.
type genCache[T any] struct {
	mu   sync.Mutex
	gen  int64
	val  T
	ok   bool
	busy bool
	took time.Duration
	at   time.Time // when val was worked out
}

// slowAnswer is how long working an answer out may take before callers stop
// waiting for a fresh one.
const slowAnswer = 300 * time.Millisecond

// rebuildGap is the least time between background rebuilds of a slow answer.
// An import changes plays many times a minute; without it every page load
// during one would start reading every play again. The answer already held
// is served in between.
const rebuildGap = 30 * time.Second

func (c *genCache[T]) get(ctx context.Context, s *Store, load func(context.Context) (T, error)) (T, error) {
	gen := s.gen.Load()
	c.mu.Lock()
	if c.ok && (c.gen == gen || c.took > slowAnswer) {
		if c.gen != gen && !c.busy && time.Since(c.at) >= rebuildGap {
			c.busy = true
			go func() {
				_, _ = c.fill(context.Background(), s, load)
				c.mu.Lock()
				c.busy = false
				c.mu.Unlock()
			}()
		}
		v := c.val
		c.mu.Unlock()
		return v, nil
	}
	c.mu.Unlock()
	return c.fill(ctx, s, load)
}

func (c *genCache[T]) fill(ctx context.Context, s *Store, load func(context.Context) (T, error)) (T, error) {
	gen := s.gen.Load()
	start := time.Now()
	v, err := load(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	c.mu.Lock()
	c.gen, c.val, c.ok, c.took, c.at = gen, v, true, time.Since(start), time.Now()
	c.mu.Unlock()
	return v, nil
}
