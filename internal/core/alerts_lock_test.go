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

// Pages read the alerts on every load. A save that waits behind another
// writer must not make them wait too.
func TestAlertsDontWaitForASlowSave(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	e := New(ctx, &config.Config{}, st, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	e.Alerts(ctx) // loaded once, as after the first page

	// Another writer holds the write lock.
	conn, err := st.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	saved := make(chan struct{})
	go func() {
		e.setAlert(ctx, "backup", "The last backup failed")
		close(saved)
	}()
	time.Sleep(200 * time.Millisecond) // the save is now waiting for the write lock

	got := make(chan []string, 1)
	go func() { got <- e.Alerts(ctx) }()
	select {
	case a := <-got:
		if len(a) != 1 || a[0] != "The last backup failed" {
			t.Fatalf("alerts: %v", a)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reading the alerts waited for the save")
	}
	conn.ExecContext(ctx, `ROLLBACK`)
	select {
	case <-saved:
	case <-time.After(10 * time.Second):
		t.Fatal("the save never finished")
	}
	if v, _ := st.GetKV(ctx, healthAlertKey); v == "" {
		t.Fatal("the alert wasn't saved")
	}
}
