package core

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// The home page never waits long for a first Continue watching list: it gets
// Pending, and the next load gets the list.
func TestUpNextNowDoesNotWaitTheFirstTime(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	e := New(ctx, &config.Config{}, st, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// A first build already under way that hasn't finished.
	slow := make(chan struct{})
	e.next.mu.Lock()
	e.next.first = map[string]chan struct{}{"Melissa": slow}
	e.next.mu.Unlock()
	start := time.Now()
	got, err := e.UpNextNow(ctx, "Melissa", 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Pending || got.At != 0 || len(got.Episodes) != 0 {
		t.Fatalf("while building: %+v", got)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("waited %v", took)
	}
	e.next.mu.Lock()
	delete(e.next.first, "Melissa")
	e.next.mu.Unlock()
	close(slow)

	// Built for real behind the page: a later load has it.
	var last *UpNext
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if last, err = e.UpNextNow(ctx, "Melissa", 5*time.Second); err == nil && !last.Pending {
			break
		}
	}
	if last == nil || last.Pending || last.At == 0 {
		t.Fatalf("never built: %+v err=%v", last, err)
	}
	// UpNext itself still waits for the answer, as the JSON API expects.
	if got, err := e.UpNext(ctx, "Kid"); err != nil || got.Pending {
		t.Fatalf("UpNext: %+v err=%v", got, err)
	}
}
