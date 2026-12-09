package core

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// eachAtOnce runs every piece, never more than previewAtOnce together.
func TestEachAtOnceRunsAllWithinTheLimit(t *testing.T) {
	var now, most atomic.Int32
	var mu sync.Mutex
	ran := map[int]bool{}
	eachAtOnce(25, func(i int) {
		n := now.Add(1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		mu.Lock()
		ran[i] = true
		mu.Unlock()
		now.Add(-1)
	})
	if len(ran) != 25 {
		t.Fatalf("ran %d of 25", len(ran))
	}
	if most.Load() > previewAtOnce {
		t.Fatalf("%d at once, limit %d", most.Load(), previewAtOnce)
	}
}

// Tags are read from every instance at once, but the page still lists
// problems in the instances' order, every time.
func TestPreviewOrderUnchangedByAskingAtOnce(t *testing.T) {
	arr := &fakeArr{tags: "[]", fail: "GET /api/v3/tag"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, _ := deleteEngine(t, srv.URL)
	ctx := context.Background()
	var first []string
	for i := 0; i < 15; i++ {
		p, err := e.PreviewDeletes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = p.Problems
			if len(first) != 2 || !strings.Contains(first[0], "sonarr") || !strings.Contains(first[1], "radarr") {
				t.Fatalf("problems: %q", first)
			}
		} else if !reflect.DeepEqual(p.Problems, first) {
			t.Fatalf("run %d: %q, first run %q", i, p.Problems, first)
		}
	}
}

// Asking Sonarr about each series at once still names a series that couldn't
// be asked once, however many recordings it has.
func TestReplacedRecordingsProblemSaidOnce(t *testing.T) {
	arr := &fakeArr{tags: "[]", fail: "GET /api/v3/episode"}
	srv := httptest.NewServer(arr)
	defer srv.Close()
	e, st := deleteEngine(t, srv.URL)
	e.plex = plex.NewClient("http://127.0.0.1:9", "x") // only needs to be there
	ctx := context.Background()
	st.DB.Exec(`UPDATE arr_items SET path='/tv/Andor' WHERE instance='sonarr' AND arr_id=5`)
	for i, key := range []string{"a1", "a2", "a3"} {
		if _, err := st.DB.Exec(`INSERT INTO plex_items(server_id,rating_key,section_id,section_title,type,title,grandparent_title,parent_idx,idx,file,seen_at)
			VALUES('srv',?,'9','DVR','episode','x','Andor (2022)',1,?,?,1)`, key, i+1, "/dvr/Andor (2022)/Season 1/Andor (2022) - S01E0"+string(rune('1'+i))+".ts"); err != nil {
			t.Fatal(err)
		}
	}
	e.SetDVRRules(ctx, DVRRules{Libraries: []string{"DVR"}})
	got, problems := e.replacedRecordings(ctx)
	if len(got) != 0 || len(problems) != 1 || !strings.Contains(problems[0], "couldn't ask sonarr") {
		t.Fatalf("got %d, problems %q", len(got), problems)
	}
}
