package plex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// A library read that times out is tried again; other reads are not.
func TestLibraryReadRetriesAfterTimeout(t *testing.T) {
	old := libraryRetryWaits
	libraryRetryWaits = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
	t.Cleanup(func() { libraryRetryWaits = old })
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			time.Sleep(300 * time.Millisecond) // past the client's timeout
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: &http.Client{Timeout: 100 * time.Millisecond}}
	var out map[string]any
	if err := c.getJSON(context.Background(), "/library/sections/1/all", nil, &out); err != nil {
		t.Fatalf("after one slow answer: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls: %d", calls.Load())
	}
	calls.Store(0)
	if err := c.getJSON(context.Background(), "/status/sessions", nil, &out); err == nil || calls.Load() != 1 {
		t.Fatalf("a sessions read must not wait and retry: err=%v calls=%d", err, calls.Load())
	}
}
