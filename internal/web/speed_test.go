package web

import (
	"context"
	"net/url"
	"testing"
	"time"
)

// A page must not wait for the database to note that a session is still in
// use: an import holds the write lock for many seconds at a time.
func TestSessionTouchDoesNotWaitForWriteLock(t *testing.T) {
	h, st := newTestServer(t, "s3cret")
	c := newClient(t, h, "10.0.2.1")
	c.form("/login", url.Values{"username": {"admin"}, "password": {"s3cret"}})
	old := time.Now().Add(-time.Hour).Unix()
	if _, err := st.DB.Exec(`UPDATE auth_sessions SET seen_at=?`, old); err != nil {
		t.Fatal(err)
	}
	// Another writer (an import) holds the lock.
	tx, err := st.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if w := c.get("/security"); w.Code != 200 {
		tx.Rollback()
		t.Fatalf("page: %d", w.Code)
	}
	took := time.Since(start)
	tx.Rollback()
	if took > touchWait {
		t.Fatalf("the page waited %v for the write lock", took)
	}
	// With the lock free, a later page notes it.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c.get("/security")
		var seen int64
		if err := st.DB.QueryRow(`SELECT seen_at FROM auth_sessions`).Scan(&seen); err == nil && seen > old {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the session's use was never noted")
}
