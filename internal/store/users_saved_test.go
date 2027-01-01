package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

// After a restart the first page gets the counts of before it, and the right
// ones follow.
func TestUsersAreKeptOverARestart(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	play := func(user string) {
		t.Helper()
		n++
		m := model.Media{Kind: model.Movie, Title: fmt.Sprintf("Film %d", n), Year: 2000}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordPlay(ctx, m.ID, user, time.Unix(int64(1_700_000_000+n), 0), "plex-live", "", false); err != nil {
			t.Fatal(err)
		}
	}
	say := func() string {
		t.Helper()
		u, err := st.Users(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, x := range u {
			out += fmt.Sprintf("%s=%d@%d ", x.Name, x.Count, x.Last-1_700_000_000)
		}
		return out
	}
	again := func() {
		t.Helper()
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
		if st, err = Open(dir); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { st.Close() }()

	play("sam")
	play("alex")
	play("sam")
	if got := say(); got != "sam=2@3 alex=1@2 " {
		t.Fatalf("users: %q", got)
	}
	if v, _ := st.GetKV(ctx, usersKey); v != "" {
		t.Errorf("a quick count was saved: %s", v)
	}
	again()
	play("alex")
	if got := say(); got != "sam=2@3 alex=2@4 " && got != "alex=2@4 sam=2@3 " {
		t.Errorf("with nothing saved it counts: %q", got)
	}

	users, _ := st.Users(ctx)
	st.saveUsers(ctx, users) // as after a slow count
	play("alex")
	again()
	if got := say(); got != "sam=2@3 alex=2@4 " && got != "alex=2@4 sam=2@3 " {
		t.Errorf("the first answer should be the saved one: %q", got)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if got := say(); got == "alex=3@5 sam=2@3 " {
			break
		} else if time.Now().After(end) {
			t.Fatalf("the right counts never came: %q", got)
		}
	}

	// Erased history doesn't come back with the next start.
	users, _ = st.Users(ctx)
	st.saveUsers(ctx, users)
	if _, err := st.Purge(ctx, nil, []string{"history"}, nil); err != nil {
		t.Fatal(err)
	}
	if v, _ := st.GetKV(ctx, usersKey); v != "" {
		t.Errorf("still saved after erasing: %s", v)
	}
	if got := say(); got != "" {
		t.Errorf("after erasing: %q", got)
	}
}

// Names don't travel in a backup of the settings alone.
func TestSavedUsersStayOutOfSettings(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	st.saveUsers(ctx, []NameCount{{Name: "sam", Count: 1}})
	if err := st.SetKV(ctx, "a_setting", "1"); err != nil {
		t.Fatal(err)
	}
	keys, err := st.strings(ctx, `SELECT k FROM kv WHERE `+kvSettingsWhere())
	if all := strings.Join(keys, " "); err != nil || strings.Contains(all, usersKey) || !strings.Contains(all, "a_setting") {
		t.Errorf("settings hold %q, %v", all, err)
	}
}
