package web

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// A notice that went out before its kind was muted says so, instead of
// "Sent · this kind is muted", which reads as if the mute didn't hold.
func TestSentBeforeTheMute(t *testing.T) {
	cfg := &config.Config{}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log)
	row := func(status, state string) noticeRow {
		k := core.KindState{Key: "app:prowlarr|grab", App: "Prowlarr", Label: "Release grabbed", Muted: state == "muted", Paused: state == "paused"}
		return noticeRow{NoticeLog: core.NoticeLog{ID: 1, Title: "Grabbed in Prowlarr", Status: status, Channel: "#prowl_noise"}, Kind: k, Has: true}
	}
	for _, c := range []struct {
		status, state, want, not string
	}{
		{"sent", "muted", "Sent to #prowl_noise</span> <span class=\"muted\">(before you muted this kind)", "this kind is muted"},
		{"sent", "paused", "(before you paused this kind)", "this kind is paused"},
		{"sent", "on", "Sent to #prowl_noise", "before you"},
		{"not sent", "muted", "this kind is muted", "before you"},
	} {
		w := httptest.NewRecorder()
		s.render(w, "notices", M{"Title": "Notification center", "Rows": []noticeRow{row(c.status, c.state)}})
		body := w.Body.String()
		if !strings.Contains(body, c.want) || strings.Contains(body, c.not) {
			t.Errorf("%s/%s: want %q, not %q in\n%s", c.status, c.state, c.want, c.not, body[strings.Index(body, "notice-list"):][:600])
		}
	}
}
