package core

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

type serviceRequest struct {
	Method, Path, Auth string
	Head               http.Header
	Query, Form        url.Values
	JSON               map[string]any
}

// serviceServer stands in for every service's own address.
func serviceServer(t *testing.T, answer func(path string) (int, string)) (string, func() []serviceRequest) {
	t.Helper()
	var mu sync.Mutex
	var got []serviceRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := serviceRequest{Method: r.Method, Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Head: r.Header, Query: r.URL.Query()}
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(r.Header.Get("Content-Type"), "form") {
			q.Form, _ = url.ParseQuery(string(b))
		} else {
			json.Unmarshal(b, &q.JSON)
		}
		mu.Lock()
		got = append(got, q)
		mu.Unlock()
		code, body := answer(r.URL.Path)
		w.WriteHeader(code)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	old := connAPI
	connAPI = map[string]string{}
	for k := range old {
		connAPI[k] = srv.URL
	}
	t.Cleanup(func() { connAPI = old })
	return srv.URL, func() []serviceRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]serviceRequest(nil), got...)
	}
}

func basicAuth(s string) string { return "Basic " + base64.StdEncoding.EncodeToString([]byte(s)) }

// withDefaults fills in what the form would.
func withDefaults(kind string, f map[string]string) NotifyConnection {
	c := NotifyConnection{Kind: kind, On: true, Send: SendAll, Fields: map[string]string{}}
	for _, fd := range connService(kind).Fields {
		c.Fields[fd.Key] = fd.Default
	}
	for k, v := range f {
		c.Fields[k] = v
	}
	return c
}

func TestServiceRequests(t *testing.T) {
	at, got := serviceServer(t, func(p string) (int, string) {
		if p == "/sendmessage" {
			return 200, "OK"
		}
		if strings.Contains(p, "by/username") {
			return 200, `{"data":{"id":"77"}}`
		}
		return 200, `{"success":true,"result":[]}`
	})
	u, _ := url.Parse(at)
	host := map[string]string{"host": u.Hostname(), "port": u.Port()}
	with := func(f map[string]string) map[string]string {
		for k, v := range host {
			f[k] = v
		}
		return f
	}
	e, ctx := noticeEngine(t), context.Background()
	const title = "Test notification"
	for _, c := range []struct {
		kind   string
		fields map[string]string
		ok     func(r []serviceRequest) bool
	}{
		{"gotify", map[string]string{"server": at, "token": "tok"}, func(r []serviceRequest) bool {
			return r[0].Path == "/message" && r[0].Query.Get("token") == "tok" && r[0].JSON["title"] == title && r[0].JSON["priority"] == 5.0
		}},
		{"join", map[string]string{"key": "k"}, func(r []serviceRequest) bool {
			return r[0].Method == "GET" && r[0].Path == "/_ah/api/messaging/v1/sendPush" && r[0].Query.Get("deviceId") == "group.all" && r[0].Query.Get("apikey") == "k"
		}},
		{"mailgun", map[string]string{"key": "k", "from": "a@example.com", "domain": "mg.example.com", "to": "b@example.com, c@example.com"}, func(r []serviceRequest) bool {
			return r[0].Path == "/v3/mg.example.com/messages" && r[0].Auth == basicAuth("api:k") && len(r[0].Form["to"]) == 2 && r[0].Form.Get("subject") == title
		}},
		{"sendgrid", map[string]string{"server": at + "/v3/", "key": "k", "from": "a@example.com", "to": "b@example.com"}, func(r []serviceRequest) bool {
			return r[0].Path == "/v3/mail/send" && r[0].Auth == "Bearer k" && r[0].JSON["personalizations"] != nil
		}},
		{"ntfy", map[string]string{"server": at, "topics": "one,two", "tags": "tv", "username": "u", "password": "p"}, func(r []serviceRequest) bool {
			return len(r) == 2 && r[0].Path == "/one" && r[1].Path == "/two" && r[0].Auth == basicAuth("u:p") && r[0].Query.Get("title") == title && r[0].Query.Get("tags") == "tv" && r[0].Query.Get("priority") == "3"
		}},
		{"prowl", map[string]string{"key": "k", "priority": "-1"}, func(r []serviceRequest) bool {
			return r[0].Path == "/publicapi/add" && r[0].Form.Get("event") == title && r[0].Form.Get("application") == "BackTrackarr" && r[0].Form.Get("priority") == "-1"
		}},
		{"pushbullet", map[string]string{"key": "k", "devices": "123,abc"}, func(r []serviceRequest) bool {
			return len(r) == 2 && r[0].Path == "/v2/pushes" && r[0].Auth == basicAuth("k:") && r[0].Form.Get("device_id") == "123" && r[1].Form.Get("device_iden") == "abc" && r[0].Form.Get("type") == "note"
		}},
		{"pushcut", map[string]string{"key": "k", "name": "My notice", "urgent": "1"}, func(r []serviceRequest) bool {
			return r[0].Path == "/v1/notifications/My notice" && r[0].Head.Get("API-Key") == "k" && r[0].JSON["isTimeSensitive"] == true
		}},
		{"pushover", map[string]string{"key": "k", "user": "u", "priority": "2"}, func(r []serviceRequest) bool {
			return r[0].Path == "/1/messages.json" && r[0].Form.Get("token") == "k" && r[0].Form.Get("user") == "u" && r[0].Form.Get("retry") == "60" && r[0].Form.Get("expire") == "3600" && r[0].Form.Get("title") == title
		}},
		{"signal", with(map[string]string{"sender": "+15550100", "to": "+15550101"}), func(r []serviceRequest) bool {
			return r[0].Path == "/v2/send" && r[0].JSON["number"] == "+15550100" && strings.HasPrefix(r[0].JSON["message"].(string), title+"\n")
		}},
		{"simplepush", map[string]string{"key": "k", "event": "tv"}, func(r []serviceRequest) bool {
			return r[0].Path == "/send" && r[0].Form.Get("key") == "k" && r[0].Form.Get("event") == "tv" && r[0].Form.Get("msg") != ""
		}},
		{"slack", map[string]string{"server": at + "/services/x", "icon": ":tv:", "channel": "#tv"}, func(r []serviceRequest) bool {
			return r[0].Path == "/services/x" && r[0].JSON["icon_emoji"] == ":tv:" && r[0].JSON["channel"] == "#tv" && r[0].JSON["username"] == "BackTrackarr" && len(r[0].JSON["attachments"].([]any)) == 1
		}},
		{"notifiarr", map[string]string{"key": "k"}, func(r []serviceRequest) bool {
			return r[0].Path == "/api/v1/notification/sonarr" && r[0].Head.Get("X-API-Key") == "k" && r[0].JSON["eventType"] == "Test"
		}},
		{"ifttt", map[string]string{"key": "k"}, func(r []serviceRequest) bool {
			return r[0].Path == "/trigger/backtrackarr/with/key/k" && r[0].JSON["value1"] == title && r[0].JSON["value2"] != ""
		}},
		{"tasker", map[string]string{"key": "k"}, func(r []serviceRequest) bool {
			return r[0].Path == "/sendmessage" && r[0].Form.Get("key") == "k" && strings.HasPrefix(r[0].Form.Get("message"), "backtrackarr=:="+title+"=:=")
		}},
		{"twitter", map[string]string{"consumer_key": "a", "consumer_secret": "b", "token": "c", "token_secret": "d", "mention": "@Someone"}, func(r []serviceRequest) bool {
			return len(r) == 2 && r[0].Path == "/2/users/by/username/Someone" && r[1].Path == "/2/dm_conversations/with/77/messages" && strings.HasPrefix(r[1].Auth, "OAuth oauth_consumer_key=")
		}},
	} {
		s, err := e.SaveConnection(ctx, withDefaults(c.kind, c.fields))
		if err != nil {
			t.Errorf("%s: %v", c.kind, err)
			continue
		}
		before := len(got())
		if err := e.TestNotifyConnection(ctx, s.ID); err != nil {
			t.Errorf("%s: %v", c.kind, err)
		} else if r := got()[before:]; len(r) == 0 || !c.ok(r) {
			t.Errorf("%s sent %+v", c.kind, r)
		}
		if err := e.RemoveConnection(ctx, s.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// Every service refuses an empty form, and a refusal never shows a secret.
func TestServiceFailures(t *testing.T) {
	at, _ := serviceServer(t, func(string) (int, string) { return 401, `{"error":"nope"}` })
	for _, s := range ConnServices {
		need := false
		for _, f := range s.Fields {
			need = need || f.Need
		}
		if c := withDefaults(s.Kind, nil); need && c.Check() == nil {
			t.Errorf("%s took an empty form", s.Kind)
		}
	}
	e := noticeEngine(t)
	e.notes.init()
	n := e.message(Notice{Title: "x"})
	for _, c := range []NotifyConnection{
		withDefaults("gotify", map[string]string{"server": at, "token": "hush"}), withDefaults("join", map[string]string{"key": "hush"}),
		withDefaults("slack", map[string]string{"server": at + "/hush"}), withDefaults("gotify", map[string]string{"server": "http://127.0.0.1:1", "token": "hush"}),
	} {
		if err := connService(c.Kind).send(e, context.Background(), c, n); err == nil || strings.Contains(err.Error(), "hush") {
			t.Errorf("%s: %v", c.Kind, err)
		}
	}
	for want, c := range map[string]NotifyConnection{
		"host is only":  withDefaults("signal", map[string]string{"host": "http://localhost", "sender": "1", "to": "2"}),
		"number":        withDefaults("signal", map[string]string{"host": "localhost", "port": "70000", "sender": "1", "to": "2"}),
		"email address": withDefaults("email", map[string]string{"server": "localhost", "from": "a@example.com", "to": "nobody"}),
		"file name":     withDefaults("script", map[string]string{"file": "../run"}),
		"64 characters": withDefaults("pushover", map[string]string{"key": "k", "user": "u", "encryption": "abcd"}),
		"topic":         withDefaults("ntfy", map[string]string{"topics": "a/b"}),
	} {
		if err := c.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v", want, err)
		}
	}
}

func TestPushoverSeal(t *testing.T) {
	key, _ := hex.DecodeString(strings.Repeat("0f", 32))
	b, err := base64.StdEncoding.DecodeString(pushoverSeal("héllo", key))
	if err != nil {
		t.Fatal(err)
	}
	b = b[:len(b)-32]
	block, _ := aes.NewCipher(key)
	text := make([]byte, len(b)-16)
	cipher.NewCBCDecrypter(block, b[:16]).CryptBlocks(text, b[16:])
	z, err := gzip.NewReader(bytes.NewReader(text[:len(text)-int(text[len(text)-1])]))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(z); string(got) != "héllo" {
		t.Errorf("got %q", got)
	}
}

const importEvent = `{"eventType":"Download","series":{"id":1,"title":"Show","path":"/tv/Show","tvdbId":5,"year":2020},"episodes":[{"seasonNumber":1,"episodeNumber":2}],"episodeFile":{"path":"/tv/Show/S01E02.mkv"}}`

func TestFileChanges(t *testing.T) {
	c := readFileChange([]byte(importEvent))
	if c == nil || !c.added || c.movie || c.ids.TVDB != 5 || c.episodes[0] != [2]int{1, 2} {
		t.Fatalf("%+v", c)
	}
	if c := readFileChange([]byte(`{"eventType":"MovieDelete","deletedFiles":true,"movie":{"title":"Film","tmdbId":3}}`)); c == nil || c.added || !c.movie {
		t.Errorf("%+v", c)
	}
	for _, none := range []string{``, `{"eventType":"Grab","series":{"tvdbId":5}}`, `{"eventType":"MovieDelete","deletedFiles":false,"movie":{"tmdbId":3}}`,
		`{"eventType":"EpisodeFileDelete","deleteReason":"upgrade","series":{"tvdbId":5},"episodes":[{"seasonNumber":1,"episodeNumber":2}]}`, `{"eventType":"Health"}`} {
		if c := readFileChange([]byte(none)); c != nil {
			t.Errorf("%s: %+v", none, c)
		}
	}
}

// A connection saved as "the same as Discord" keeps sending what that was,
// and one of a kind that is gone is dropped.
func TestTidyConnections(t *testing.T) {
	e, ctx := noticeEngine(t), context.Background()
	b, _ := json.Marshal(NotifySettings{Rules: map[string]NotifyRule{"watched": {On: true}, "backup_failed": {}},
		Connections: []NotifyConnection{{ID: "a", Kind: "webhook", On: true, Send: "same"}, {ID: "b", Kind: "plex", On: true, Send: "all"}}})
	if err := e.st.SetKV(ctx, notifyKey, string(b)); err != nil {
		t.Fatal(err)
	}
	l := e.NotifySettings(ctx).Connections
	if len(l) != 2 || l[1].Kind != ConnHere || l[0].Send != SendPick || !l[0].Kinds["event|watched"] || l[0].Kinds["event|backup_failed"] || l[0].Kinds["sonarr|grab"] {
		t.Errorf("%+v", l)
	}
}

// One that is off can be saved half filled in, but not switched on or tested.
func TestConnectionOff(t *testing.T) {
	e, ctx := noticeEngine(t), context.Background()
	c := withDefaults("gotify", nil)
	c.On = false
	c, err := e.SaveConnection(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	if e.TestNotifyConnection(ctx, c.ID) == nil {
		t.Error("an unfinished connection was tested")
	}
	c.On = true
	if _, err := e.SaveConnection(ctx, c); err == nil {
		t.Error("switched on without a server")
	}
}

func TestScriptConnection(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell")
	}
	e, ctx := noticeEngine(t), context.Background()
	e.cfg.DataDir = t.TempDir()
	dir := filepath.Join(e.cfg.DataDir, "scripts")
	os.MkdirAll(dir, 0o755)
	t.Setenv("PLEX_TOKEN", "hush")
	os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\nenv > out.txt\ncat > in.json\n"), 0o755)
	os.WriteFile(filepath.Join(dir, "plain.txt"), []byte("x"), 0o644)
	os.Symlink("/bin/ls", filepath.Join(dir, "link"))
	m := e.message(Notice{Event: "watched", Title: "It's $(id)"})
	if err := sendScript(e, ctx, withDefaults("script", map[string]string{"file": "run.sh"}), m); err != nil {
		t.Fatal(err)
	}
	env, _ := os.ReadFile(filepath.Join(dir, "out.txt"))
	in, _ := os.ReadFile(filepath.Join(dir, "in.json"))
	if !strings.Contains(string(env), "BackTrackarr_Title=It's $(id)\n") || !strings.Contains(string(env), "BackTrackarr_EventType=watched\n") || strings.Contains(string(env), "hush") || !strings.Contains(string(in), `"notice"`) {
		t.Errorf("env %s\nin %s", env, in)
	}
	for _, f := range []string{"plain.txt", "link", "missing"} {
		if sendScript(e, ctx, withDefaults("script", map[string]string{"file": f}), m) == nil {
			t.Errorf("%s ran", f)
		}
	}
}

func TestEmailConnection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		all, r := "", bufio.NewReader(conn)
		io.WriteString(conn, "220 hi\r\n")
		for data := false; ; {
			l, err := r.ReadString('\n')
			if err != nil {
				break
			}
			all += l
			switch {
			case data && l == ".\r\n":
				data = false
				io.WriteString(conn, "250 ok\r\n")
			case data:
			case strings.HasPrefix(l, "EHLO"):
				io.WriteString(conn, "250-hi\r\n250 AUTH LOGIN PLAIN\r\n")
			case strings.HasPrefix(l, "AUTH"):
				io.WriteString(conn, "235 ok\r\n")
			case strings.HasPrefix(l, "DATA"):
				data = true
				io.WriteString(conn, "354 go\r\n")
			default:
				io.WriteString(conn, "250 ok\r\n")
			}
			if strings.HasPrefix(l, "QUIT") {
				break
			}
		}
		got <- all
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	e := noticeEngine(t)
	f := map[string]string{"server": "127.0.0.1", "port": port, "username": "u", "password": "p", "from": "BackTrackarr <a@example.com>", "to": "b@example.com", "bcc": "c@example.com"}
	if err := sendEmail(e, context.Background(), withDefaults("email", f), e.message(Notice{Title: "Héat\r\nBcc: x@example.com", Description: "watched"})); err != nil {
		t.Fatal(err)
	}
	all := <-got
	for _, want := range []string{"AUTH PLAIN", "RCPT TO:<b@example.com>", "RCPT TO:<c@example.com>", "To: <b@example.com>", "Subject: =?utf-8?q?", base64.StdEncoding.EncodeToString([]byte("watched"))} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in\n%s", want, all)
		}
	}
	if strings.Contains(all, "\nBcc:") || strings.Contains(all, "x@example.com>") {
		t.Error("a header was let in, or the bcc was shown")
	}
}

// Without a channel ID Notifiarr only takes what Sonarr and the like do. The
// rest is left out, and never counts as a failure that pauses the connection.
func TestNotifiarrWithoutChannel(t *testing.T) {
	_, got := serviceServer(t, func(string) (int, string) { return 200, `{}` })
	e := noticeEngine(t)
	ctx := context.Background()
	c, err := e.SaveConnection(ctx, withDefaults("notifiarr", map[string]string{"key": "k"}))
	if err != nil {
		t.Fatal(err)
	}
	c.Send = SendAll
	if c, err = e.SaveConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	goes := func(n Notice) bool {
		for _, o := range e.connectionsFor(e.NotifySettings(ctx), n) {
			if o.ID == c.ID {
				return true
			}
		}
		return false
	}
	own := Notice{Event: "playing", Title: "x"}
	arr := Notice{Event: "playing", Title: "x", raw: []byte(importEvent)}
	if goes(own) || !goes(arr) {
		t.Errorf("without a channel: own %v, Sonarr's %v", goes(own), goes(arr))
	}
	if !e.TestsAsSonarr(ctx, c.ID) {
		t.Error("the test doesn't say it looks like Sonarr's")
	}
	c.Fields["channel"] = "123"
	if _, err := e.SaveConnection(ctx, c); err != nil {
		t.Fatal(err)
	}
	if !goes(own) || !goes(arr) || e.TestsAsSonarr(ctx, c.ID) {
		t.Error("with a channel everything should go")
	}
	if err := e.TestNotifyConnection(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	r := got()
	last := r[len(r)-1]
	if last.Path != "/api/v1/notification/passthrough" || !strings.Contains(string(asJSON(t, last.JSON)), "test message from BackTrackarr") {
		t.Errorf("test with a channel sent %+v", last)
	}
}

func asJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
