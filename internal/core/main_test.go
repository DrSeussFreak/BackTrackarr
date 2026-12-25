package core

import (
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Tests never reach the real Discord. How soon it turned a made-up webhook
// down decided whether a notice still read "waiting", and so whether a test
// passed. This stand-in accepts every post.
func TestMain(m *testing.M) {
	http.DefaultTransport = pretendDiscord{http.DefaultTransport}
	os.Exit(m.Run())
}

type pretendDiscord struct{ next http.RoundTripper }

func (p pretendDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	h := r.URL.Hostname()
	if h != "discord.com" && !strings.HasSuffix(h, ".discord.com") {
		return p.next.RoundTrip(r)
	}
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
		r.Body.Close()
	}
	return &http.Response{Status: "204 No Content", StatusCode: http.StatusNoContent, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Body: http.NoBody, Request: r}, nil
}

// storeDir is t.TempDir for a database. Pages start work in the background,
// and a query still running when the test ends writes to the folder for a
// moment after the store closes, so removing it is tried for a while.
func storeDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "bt-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		var err error
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if err = os.RemoveAll(dir); err == nil {
				return
			}
		}
		t.Errorf("the test's folder is still in use: %v", err)
	})
	return dir
}
