package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
)

func TestSlowAnswersDoNotMakePagesWait(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	n := 0
	play := func(user, source string) {
		t.Helper()
		n++
		m := model.Media{Kind: model.Movie, Title: fmt.Sprintf("Film %d", n), Year: 2000}
		if err := st.UpsertMedia(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if _, err := st.RecordPlay(ctx, m.ID, user, time.Now(), source, "", false); err != nil {
			t.Fatal(err)
		}
	}
	names := func() string {
		t.Helper()
		u, err := st.Users(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out := ""
		for _, x := range u {
			out += fmt.Sprintf("%s=%d ", x.Name, x.Count)
		}
		return out
	}
	play("sam", "plex-webhook")
	play("sam", "plex-live")
	play("sam", "trakt-import")
	if got := names(); got != "sam=3 " {
		t.Fatalf("users: %q", got)
	}
	// Source families are folded from the per-source totals.
	fams, err := st.PlaySourceFamilies(ctx)
	if err != nil || len(fams) != 2 || fams[0].Name != "plex" || fams[0].Count != 2 || fams[1].Name != "trakt" || fams[1].Count != 1 {
		t.Fatalf("families: %+v %v", fams, err)
	}
	// Quick to work out: fresh at once.
	play("alex", "plex-webhook")
	if got := names(); got != "sam=3 alex=1 " {
		t.Fatalf("a quick answer should be fresh: %q", got)
	}
	// Pretend it is slow: the page gets what was held, the fresh answer follows.
	st.usersC.mu.Lock()
	st.usersC.took = time.Minute
	st.usersC.at = time.Time{} // and last built long ago
	st.usersC.mu.Unlock()
	play("alex", "plex-webhook")
	if got := names(); got != "sam=3 alex=1 " {
		t.Fatalf("a slow answer should not be waited for: %q", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st.usersC.mu.Lock()
		fresh := st.usersC.gen == st.gen.Load() && !st.usersC.busy
		st.usersC.took = time.Minute
		st.usersC.mu.Unlock()
		if fresh {
			if got := names(); got != "sam=3 alex=2 " {
				t.Fatalf("after the refresh: %q", got)
			}
			// Just rebuilt: another change is served stale, with no rebuild
			// started until rebuildGap has passed.
			play("alex", "plex-webhook")
			if got := names(); got != "sam=3 alex=2 " {
				t.Fatalf("within the gap the held answer is served: %q", got)
			}
			st.usersC.mu.Lock()
			busy := st.usersC.busy
			st.usersC.mu.Unlock()
			if busy {
				t.Fatal("a rebuild started within rebuildGap")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the fresh answer never arrived")
}
