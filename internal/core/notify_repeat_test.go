package core

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Sonarr's "Download" and then "ImportComplete" for the same episode is
// logged and sent once; an import with something new in it still goes.
func TestImportCompleteIsNotARepeat(t *testing.T) {
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer discord.Close()
	old := webhookAllowed
	webhookAllowed = func(string) bool { return true }
	t.Cleanup(func() { webhookAllowed = old })
	srv := httptest.NewServer(&fakeArr{tags: "[]"})
	defer srv.Close()
	e, _ := deleteEngine(t, srv.URL)
	ctx := context.Background()
	t.Cleanup(func() { waitSent(e) }) // nothing still writing when the test's folder goes
	e.SetNotifySettings(ctx, NotifySettings{
		Channels: []NotifyChannel{{ID: "tv", Name: "TV", URL: discord.URL + "/tv"}},
		Arr:      map[string]ArrNotify{"sonarr": {On: true, Channel: "tv"}}})
	send := func(body string) {
		t.Helper()
		if _, err := e.ArrEvent(ctx, "sonarr", []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	imports := func() (n int, last NoticeLog) {
		for _, l := range e.RecentNotices(ctx) {
			if strings.HasPrefix(l.Title, "Imported") {
				if n == 0 {
					last = l
				}
				n++
			}
		}
		return n, last
	}
	series := `"series":{"id":5,"title":"St. Denis Medical","year":2024}`
	send(`{"eventType":"Download",` + series + `,"episodes":[{"seasonNumber":3,"episodeNumber":7,"title":"Santa"}],"episodeFile":{"quality":"WEBDL-1080p","relativePath":"S03E07.mkv","size":1000}}`)
	send(`{"eventType":"ImportComplete",` + series + `,"episodes":[{"seasonNumber":3,"episodeNumber":7,"title":"Santa"}],"episodeFiles":[{"quality":"WEBDL-1080p","relativePath":"S03E07.mkv"}]}`)
	if n, l := imports(); n != 1 || len(l.Fields) < 3 {
		t.Fatalf("logged %d imports, the one kept: %+v", n, l)
	}
	// A whole season: each file, then the summary of all of them, once each.
	send(`{"eventType":"Download",` + series + `,"episodes":[{"seasonNumber":3,"episodeNumber":8}]}`)
	send(`{"eventType":"ImportComplete",` + series + `,"episodes":[{"seasonNumber":3,"episodeNumber":7},{"seasonNumber":3,"episodeNumber":8}]}`)
	if n, _ := imports(); n != 2 {
		t.Fatalf("season: %d imports", n)
	}
	// ImportComplete on its own (Download unticked in Sonarr) still goes, with its file.
	send(`{"eventType":"ImportComplete",` + series + `,"episodes":[{"seasonNumber":3,"episodeNumber":9}],"episodeFiles":[{"quality":"HDTV-720p","relativePath":"S03E09.mkv"}]}`)
	if n, l := imports(); n != 3 || !strings.Contains(l.Title, "S03E09") || len(l.Fields) < 2 {
		t.Fatalf("alone: %d %+v", n, l)
	}
}

// waitSent waits, a few seconds at most, until no notice is waiting to go.
func waitSent(e *Engine) {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		waiting := false
		for _, n := range e.RecentNotices(context.Background()) {
			waiting = waiting || n.Status == "waiting"
		}
		if !waiting {
			return
		}
	}
}
