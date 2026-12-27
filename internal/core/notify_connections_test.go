package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type sentRequest struct {
	Method, Path, User, Pass, Custom string
	Body                             map[string]any
}

// connectionServer stands in for a webhook, Apprise and Telegram.
func connectionServer(t *testing.T, answer func(path string) (int, string)) (string, func() []sentRequest) {
	t.Helper()
	var mu sync.Mutex
	var got []sentRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := sentRequest{Method: r.Method, Path: r.URL.Path, Custom: r.Header.Get("X-Custom")}
		q.User, q.Pass, _ = r.BasicAuth()
		json.NewDecoder(r.Body).Decode(&q.Body)
		mu.Lock()
		got = append(got, q)
		mu.Unlock()
		code, body := answer(r.URL.Path)
		w.WriteHeader(code)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []sentRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]sentRequest(nil), got...)
	}
}

func noticeEngine(t *testing.T) *Engine {
	t.Helper()
	arr := httptest.NewServer(&fakeArr{tags: "[]"})
	t.Cleanup(arr.Close)
	e, _ := deleteEngine(t, arr.URL)
	return e
}

func noticeWait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out waiting for " + what)
}

const testBot = "123456789:AAEabcdefghijklmnopqrstuvwxyz"

// Each kind makes the request Sonarr's own connection of that kind makes.
func TestConnectionRequests(t *testing.T) {
	at, got := connectionServer(t, func(string) (int, string) { return 200, `{"ok":true}` })
	old := telegramAPI
	telegramAPI = at
	t.Cleanup(func() { telegramAPI = old })
	e, ctx := noticeEngine(t), context.Background()
	for _, c := range []NotifyConnection{
		{Kind: ConnWebhook, URL: at + "/hook", Method: "PUT", Username: "u", Password: "p", Headers: [][2]string{{"X-Custom", "yes"}}},
		{Kind: ConnApprise, URL: at + "/", ConfigKey: "home", Tags: "tv,films"},
		{Kind: ConnApprise, URL: at, Stateless: "json://example.com", Type: "warning"},
		{Kind: ConnTelegram, BotToken: testBot, ChatID: "-100123", TopicID: 7, Silent: true, AppName: true},
	} {
		c.On = true
		c, err := e.SaveConnection(ctx, c)
		if err != nil {
			t.Fatal(c.Kind, err)
		}
		if err := e.TestNotifyConnection(ctx, c.ID); err != nil {
			t.Fatal(c.Kind, err)
		}
	}
	r := got()
	if len(r) != 4 {
		t.Fatalf("%d requests", len(r))
	}
	if w := r[0]; w.Method != "PUT" || w.Path != "/hook" || w.User != "u" || w.Pass != "p" || w.Custom != "yes" || w.Body["eventType"] != "Test" || w.Body["instanceName"] != "BackTrackarr" {
		t.Errorf("webhook: %+v", w)
	}
	if a := r[1]; a.Method != "POST" || a.Path != "/notify/home" || a.Body["tag"] != "tv,films" || a.Body["title"] != "Test notification" || a.Body["type"] != "info" || a.Body["urls"] != nil {
		t.Errorf("apprise: %+v", a)
	}
	if a := r[2]; a.Path != "/notify" || a.Body["urls"] != "json://example.com" || a.Body["type"] != "warning" {
		t.Errorf("stateless apprise: %+v", a)
	}
	if g := r[3]; g.Path != "/bot"+testBot+"/sendMessage" || g.Body["chat_id"] != "-100123" || g.Body["message_thread_id"] != 7.0 || g.Body["parse_mode"] != "HTML" ||
		g.Body["disable_notification"] != true || !strings.HasPrefix(g.Body["text"].(string), "<b>BackTrackarr - Test notification</b>\n") {
		t.Errorf("telegram: %+v", g)
	}
}

func TestConnectionChecks(t *testing.T) {
	for want, c := range map[string]NotifyConnection{
		"http://":      {Kind: ConnWebhook, URL: "example.com", Method: "POST"},
		"POST or PUT":  {Kind: ConnWebhook, URL: "http://example.com", Method: "GET"},
		"header":       {Kind: ConnWebhook, URL: "http://example.com", Method: "POST", Headers: [][2]string{{"bad name", "x"}}},
		"not both":     {Kind: ConnApprise, URL: "http://localhost:8000", ConfigKey: "a", Stateless: "json://x"},
		"a-z":          {Kind: ConnApprise, URL: "http://localhost:8000", ConfigKey: "A_b"},
		"tags":         {Kind: ConnApprise, URL: "http://localhost:8000", Stateless: "json://x", Tags: "tv"},
		"bot token":    {Kind: ConnTelegram, BotToken: "nope", ChatID: "1"},
		"chat ID":      {Kind: ConnTelegram, BotToken: testBot},
		"greater than": {Kind: ConnTelegram, BotToken: testBot, ChatID: "1", TopicID: 1},
	} {
		if err := c.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v", want, err)
		}
	}
}

// A connection's own choice decides what it gets, whatever Discord does; a
// mute silences it everywhere; and an arr event keeps every field.
func TestConnectionChoices(t *testing.T) {
	at, got := connectionServer(t, func(string) (int, string) { return 200, "" })
	e, ctx := noticeEngine(t), context.Background()
	add := func(name, send string, kinds map[string]bool) {
		if _, err := e.SaveConnection(ctx, NotifyConnection{Kind: ConnWebhook, Name: name, On: true, Send: send, Kinds: kinds, URL: at + "/" + name, Method: "POST"}); err != nil {
			t.Fatal(err)
		}
	}
	add("same", SendPick, nil) // nothing ticked
	add("all", SendAll, nil)
	add("pick", SendPick, map[string]bool{"sonarr|grab": true})
	paths := func() string {
		m := map[string]bool{}
		for _, r := range got() {
			m[r.Path] = true
		}
		s := ""
		for _, p := range []string{"/same", "/all", "/pick"} {
			if m[p] {
				s += p
			}
		}
		return s
	}
	e.notifyArr(ctx, "sonarr", []byte(`{"eventType":"Grab","instanceName":"sonarr","series":{"id":12345678901,"title":"Show"},"episodes":[{"id":1,"seasonNumber":1,"episodeNumber":2,"title":"Two"}],"release":{"releaseTitle":"Show.S01E02"},"extra":"kept"}`))
	noticeWait(t, "two connections", func() bool { return len(got()) >= 2 })
	time.Sleep(50 * time.Millisecond)
	if p := paths(); p != "/all/pick" {
		t.Fatalf("went to %q", p)
	}
	b := got()[0].Body
	if b["eventType"] != "Grab" || b["extra"] != "kept" || b["notice"] == nil {
		t.Errorf("payload: %v", b)
	}
	log := e.RecentNotices(ctx)
	if len(log) != 1 {
		t.Fatalf("one notice, one line: %+v", log)
	}
	noticeWait(t, "both noted as sent", func() bool {
		l := e.RecentNotices(ctx)[0]
		return l.Channel == "BackTrackarr" && l.Status == "sent" && len(l.Also) == 2 && l.Also[0].Status == "sent" && l.Also[1].Status == "sent"
	})
	if err := e.SetMuted(ctx, "event|watched", true); err != nil {
		t.Fatal(err)
	}
	if err := e.SetMuted(ctx, "event|job_failed", false); err != nil {
		t.Fatal(err)
	}
	before := len(got())
	e.Notify(Notice{Event: "watched", Title: "Muted"})
	e.Notify(Notice{Event: "job_failed", Title: "Failed"})
	noticeWait(t, "the unmuted one", func() bool { return len(got()) >= before+1 })
	time.Sleep(50 * time.Millisecond)
	for _, r := range got()[before:] {
		if n := r.Body["notice"].(map[string]any); n["title"] != "Failed" || r.Path == "/pick" {
			t.Errorf("sent %v to %s", n["title"], r.Path)
		}
	}
}

// Failures are put in plain words, and never carry the address or the token.
func TestConnectionFailures(t *testing.T) {
	code, body := 0, ""
	at, _ := connectionServer(t, func(string) (int, string) { return code, body })
	old := telegramAPI
	telegramAPI = at
	t.Cleanup(func() { telegramAPI = old })
	e, ctx := noticeEngine(t), context.Background()
	save := func(c NotifyConnection) string {
		c, err := e.SaveConnection(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return c.ID
	}
	tg := save(NotifyConnection{Kind: ConnTelegram, On: true, BotToken: testBot, ChatID: "5"})
	ap := save(NotifyConnection{Kind: ConnApprise, On: true, URL: at, ConfigKey: "k"})
	wh := save(NotifyConnection{Kind: ConnWebhook, On: true, URL: at + "/secret", Method: "POST"})
	gone := save(NotifyConnection{Kind: ConnWebhook, On: true, URL: "http://127.0.0.1:1/secret", Method: "POST"})
	for _, c := range []struct {
		id         string
		code       int
		body, want string
	}{
		{tg, 401, `{}`, "bot token"},
		{tg, 400, `{"description":"Bad Request: chat not found"}`, "chat ID"},
		{tg, 400, `{"description":"Bad Request: message thread not found"}`, "topic ID"},
		{ap, 204, ``, "configuration key"},
		{ap, 424, `{}`, "at least one service"},
		{ap, 400, `{"error":"Bad tag"}`, "Bad tag"},
		{wh, 403, ``, "sign-in"},
		{wh, 302, ``, "another address"},
		{wh, 500, ``, "error (500)"},
		{gone, 0, ``, "couldn't be reached"},
	} {
		code, body = c.code, c.body
		err := e.TestNotifyConnection(ctx, c.id)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%d %s: want %q, got %v", c.code, c.body, c.want, err)
		} else if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), testBot) {
			t.Errorf("a secret leaked: %v", err)
		}
	}
	code, body = 200, `{"ok":true,"result":[{"message":{"chat":{"id":11,"title":"Old"}}},{"my_chat_member":{"chat":{"id":-22,"title":"Home"}}}]}`
	if id, name, err := e.TelegramChat(ctx, testBot); id != "-22" || name != "Home" || err != nil {
		t.Errorf("chat: %q %q %v", id, name, err)
	}
	// Removing one forgets it.
	if err := e.RemoveConnection(ctx, tg); err != nil {
		t.Fatal(err)
	}
	if e.TestNotifyConnection(ctx, tg) == nil || len(e.NotifySettings(ctx).Connections) != 4 {
		t.Error("still there after Remove")
	}
}
