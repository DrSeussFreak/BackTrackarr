package core

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// The Connections page keeps a test's answer, but the last upload moves on
// with every backup.
func TestDriveLastUploadStaysCurrent(t *testing.T) {
	t.Setenv("GDRIVE_CLIENT_ID", "id")
	t.Setenv("GDRIVE_CLIENT_SECRET", "secret")
	ctx := context.Background()
	e, st, _ := testEngine(t, newFakePlex("srvA"), &config.Config{})
	st.SetKV(ctx, connResultKey+"gdrive", `{"id":"gdrive","status":"ok","details":["Connected as Sam","Last upload 2020-01-01 00:00"]}`)
	details := func() []string {
		for _, r := range e.ConnStates(ctx) {
			if r.ID == "gdrive" {
				return r.Details
			}
		}
		t.Fatal("Google Drive isn't listed")
		return nil
	}
	if d := details(); !slices.Contains(d, "Last upload 2020-01-01 00:00") {
		t.Fatalf("with nothing newer, the test's own line stays: %q", d)
	}
	st.SetKV(ctx, driveStatusKey, `{"at":1798400000,"file":"b.btbak"}`)
	if d := details(); len(d) != 2 || d[0] != "Connected as Sam" || !strings.HasPrefix(d[1], "Last upload 2026-12-2") {
		t.Fatalf("details: %q", d)
	}
}
