package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
)

// The connections that do more than pass a message on: email, a script, and
// Trakt's collection.

// fileChange is Sonarr or Radarr adding or deleting files.
type fileChange struct {
	added    bool
	movie    bool
	title    string
	year     int
	ids      model.IDs
	episodes [][2]int // season and number
}

func readFileChange(raw []byte) *fileChange {
	if len(raw) == 0 {
		return nil
	}
	type item struct {
		Title, ImdbID        string
		Year, TvdbID, TmdbID int
	}
	var p struct {
		EventType, DeleteReason string
		Series, Movie           *item
		Episodes                []struct{ SeasonNumber, EpisodeNumber int }
		DeletedFiles            json.RawMessage // true or false, or the replaced files
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	it := p.Series
	if it == nil {
		it = p.Movie
	}
	if it == nil || strings.EqualFold(p.DeleteReason, "upgrade") { // a better file takes its place
		return nil
	}
	c := &fileChange{movie: p.Movie != nil, title: it.Title, year: it.Year, ids: model.IDs{IMDB: it.ImdbID, TMDB: it.TmdbID, TVDB: it.TvdbID}}
	switch strings.ToLower(p.EventType) {
	case "download", "importcomplete":
		c.added = true
	case "episodefiledelete", "moviefiledelete":
	case "moviedelete":
		if string(p.DeletedFiles) != "true" {
			return nil // left on the disk: nothing changed
		}
	default:
		return nil
	}
	for _, ep := range p.Episodes {
		c.episodes = append(c.episodes, [2]int{ep.SeasonNumber, ep.EpisodeNumber})
	}
	if c.ids.Empty() || !c.movie && len(c.episodes) == 0 {
		return nil // nothing to match it by
	}
	return c
}

func sendTrakt(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	t, ok := e.Sink("trakt").(*sinks.Trakt)
	if !ok || !t.Ready(ctx) {
		return errors.New("Trakt isn't connected. Connect it on Connections first")
	}
	if m.file == nil {
		return nil // the Test: Trakt is connected
	}
	if err := t.Collect(ctx, m.file.added, m.file.movie, m.file.title, m.file.year, m.file.ids, m.file.episodes); err != nil {
		if sinks.StatusOf(err) == 0 || sinks.StatusOf(err) >= 500 || sinks.StatusOf(err) == 429 {
			return fmt.Errorf("Trakt couldn't be reached: %w", errTryLater)
		}
		return fmt.Errorf("Trakt refused it (%d)", sinks.StatusOf(err))
	}
	return nil
}

// sendScript runs a program from the scripts folder. Only what an admin put
// there can run, and it gets none of BackTrackarr's own settings or keys.
func sendScript(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	dir, err := filepath.Abs(filepath.Join(e.cfg.DataDir, "scripts"))
	if err != nil {
		return err
	}
	name := c.f("file")
	file := filepath.Join(dir, name)
	info, err := os.Lstat(file)
	switch {
	case !scriptName.MatchString(name) || err != nil || !info.Mode().IsRegular():
		return errors.New("there is no \"" + name + "\" in the scripts folder in BackTrackarr's data folder")
	case info.Mode()&0o111 == 0 && os.PathSeparator == '/':
		return errors.New("\"" + name + "\" isn't executable")
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	event := m.n.Event
	if _, t, ok := strings.Cut(m.n.mute, "|"); ok {
		event = t
	}
	from := firstNonEmpty(m.n.From, "BackTrackarr")
	in, _ := json.Marshal(webhookBody(e, m.n))
	cmd := exec.CommandContext(ctx, file)
	cmd.Dir, cmd.Stdin, cmd.WaitDelay = dir, bytes.NewReader(in), 2*time.Second
	for _, k := range []string{"PATH", "HOME", "TZ", "LANG", "SystemRoot"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	clean := strings.NewReplacer("\x00", "")
	for k, v := range map[string]string{"EventType": event, "Title": m.title, "Message": m.text, "From": from, "Link": m.link} {
		cmd.Env = append(cmd.Env, "BackTrackarr_"+k+"="+clean.Replace(v))
	}
	if err := cmd.Run(); err != nil {
		var code *exec.ExitError
		switch {
		case ctx.Err() != nil:
			return errors.New("the script took longer than 50 seconds and was stopped")
		case errors.As(err, &code):
			return fmt.Errorf("the script ended with code %d", code.ExitCode())
		}
		return errors.New("the script couldn't be started. In Docker it has to be a self-contained program, not a shell or Python script")
	}
	return nil
}

func sendEmail(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	from, err := mail.ParseAddress(c.f("from"))
	if err != nil {
		return errors.New("the from address isn't an email address")
	}
	var rcpt []string
	head := func(key string) string {
		var l []string
		for _, a := range c.list(key) {
			if p, err := mail.ParseAddress(a); err == nil {
				rcpt, l = append(rcpt, p.Address), append(l, p.String())
			}
		}
		return strings.Join(l, ", ")
	}
	var b bytes.Buffer
	line := func(k, v string) {
		if v != "" {
			b.WriteString(k + ": " + v + "\r\n")
		}
	}
	line("From", from.String())
	line("To", head("to"))
	line("Cc", head("cc"))
	_ = head("bcc") // told to the server only
	line("Subject", mime.QEncoding.Encode("utf-8", strings.NewReplacer("\r", " ", "\n", " ").Replace(m.title)))
	line("Date", time.Now().Format(time.RFC1123Z))
	line("Message-ID", "<"+newNotifyID()+newNotifyID()+"@backtrackarr>")
	line("MIME-Version", "1.0")
	line("Content-Type", "text/plain; charset=utf-8")
	line("Content-Transfer-Encoding", "base64")
	b.WriteString("\r\n")
	for t := base64.StdEncoding.EncodeToString([]byte(m.full())); t != ""; {
		n := min(76, len(t))
		b.WriteString(t[:n] + "\r\n")
		t = t[n:]
	}
	host, port := c.f("server"), c.f("port")
	busy := func(error) error { return fmt.Errorf("the mail server couldn't be reached: %w", errTryLater) }
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return busy(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	secure := port == "465" && c.f("encryption") != "2"
	if secure {
		conn = tls.Client(conn, &tls.Config{ServerName: host})
	}
	cl, err := smtp.NewClient(conn, host)
	if err != nil {
		return busy(err)
	}
	defer cl.Close()
	if ok, _ := cl.Extension("STARTTLS"); ok && !secure && c.f("encryption") != "2" {
		if err := cl.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return errors.New("the mail server's encryption couldn't be checked: " + cut(err.Error(), 160))
		}
		secure = true
	}
	if !secure && c.f("encryption") == "1" {
		return errors.New("the mail server doesn't offer encryption")
	}
	if u := c.f("username"); u != "" {
		var auth smtp.Auth = smtp.PlainAuth("", u, c.f("password"), host)
		if _, kinds := cl.Extension("AUTH"); !strings.Contains(kinds, "PLAIN") && strings.Contains(kinds, "LOGIN") {
			auth = &loginAuth{u, c.f("password")}
		}
		if err := cl.Auth(auth); err != nil {
			if !secure {
				return errors.New("the password wasn't sent, or wasn't accepted: the mail server isn't using encryption")
			}
			return errors.New("the mail server didn't accept the user name and password")
		}
	}
	if err := cl.Mail(from.Address); err != nil {
		return errors.New("the mail server refused the from address: " + cut(err.Error(), 160))
	}
	for _, a := range rcpt {
		if err := cl.Rcpt(a); err != nil {
			return errors.New("the mail server refused " + a + ": " + cut(err.Error(), 160))
		}
	}
	w, err := cl.Data()
	if err == nil {
		if _, err = w.Write(b.Bytes()); err == nil {
			err = w.Close()
		}
	}
	if err != nil {
		return errors.New("the mail server refused the message: " + cut(err.Error(), 160))
	}
	_ = cl.Quit()
	return nil
}

// loginAuth is the older sign-in some servers still want, only when encrypted.
type loginAuth struct{ user, pass string }

func (a *loginAuth) Start(s *smtp.ServerInfo) (string, []byte, error) {
	if !s.TLS && s.Name != "localhost" && s.Name != "127.0.0.1" {
		return "", nil, errors.New("not encrypted")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(from []byte, more bool) ([]byte, error) {
	switch q := strings.ToLower(string(from)); {
	case !more:
		return nil, nil
	case strings.HasPrefix(q, "user"):
		return []byte(a.user), nil
	case strings.HasPrefix(q, "pass"):
		return []byte(a.pass), nil
	}
	return nil, errors.New("the server asked something unexpected")
}
