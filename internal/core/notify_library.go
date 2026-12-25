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
	"net/http"
	"net/mail"
	"net/smtp"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/model"
	"github.com/DrSeussFreak/BackTrackarr/internal/sinks"
)

// The connections that do more than pass a message on: email, a script, and
// the ones that tell a library which files changed.

// fileChange is what an event says about files: Sonarr, Radarr or Whisparr
// added, renamed or removed some.
type fileChange struct {
	what     string // added, renamed or removed
	folder   string // the show's or film's own
	files    []string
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
	type file struct{ Path string }
	type item struct {
		Title, Path, FolderPath, ImdbID string
		Year, TvdbID, TmdbID            int
	}
	var p struct {
		EventType     string
		Series, Movie *item
		Episodes      []struct{ SeasonNumber, EpisodeNumber int }
		EpisodeFile   *file
		MovieFile     *file
		EpisodeFiles  []file
		DeletedFiles  json.RawMessage // true or false, or the replaced files
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	c := &fileChange{movie: p.Movie != nil}
	it := p.Series
	if it == nil {
		it = p.Movie
	}
	if it == nil {
		return nil
	}
	switch strings.ToLower(p.EventType) {
	case "download", "importcomplete":
		c.what = "added"
	case "rename":
		c.what = "renamed"
	case "episodefiledelete", "moviefiledelete":
		c.what = "removed"
	case "seriesdelete", "moviedelete":
		if string(p.DeletedFiles) != "true" {
			return nil // left on the disk: nothing changed
		}
		c.what = "removed"
	default:
		return nil
	}
	c.title, c.year, c.folder = it.Title, it.Year, firstNonEmpty(it.Path, it.FolderPath)
	c.ids = model.IDs{IMDB: it.ImdbID, TMDB: it.TmdbID, TVDB: it.TvdbID}
	for _, f := range []*file{p.EpisodeFile, p.MovieFile} {
		if f != nil && f.Path != "" {
			c.files = append(c.files, f.Path)
		}
	}
	for _, f := range p.EpisodeFiles {
		if f.Path != "" && len(c.files) < 200 {
			c.files = append(c.files, f.Path)
		}
	}
	for _, ep := range p.Episodes {
		c.episodes = append(c.episodes, [2]int{ep.SeasonNumber, ep.EpisodeNumber})
	}
	return c
}

func sendEmby(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	h := map[string]string{"X-MediaBrowser-Token": c.f("key"), "Authorization": `MediaBrowser Token="` + strings.ReplaceAll(c.f("key"), `"`, "") + `"`}
	if m.n.Event == "Test" {
		if err := e.tell(ctx, "The server", ask{method: http.MethodGet, url: c.server() + "/System/Configuration", h: h}); err != nil {
			return err
		}
	}
	if c.on("update") && m.file != nil && m.file.folder != "" {
		kind := map[string]string{"added": "Created", "renamed": "Modified", "removed": "Deleted"}[m.file.what]
		if err := e.tell(ctx, "The server", ask{url: c.server() + "/Library/Media/Updated", h: h, json: map[string]any{"Updates": []any{map[string]string{"Path": c.mapped(m.file.folder), "UpdateType": kind}}}}); err != nil {
			return err
		}
	}
	if !c.on("notify") {
		return nil
	}
	return e.tell(ctx, "The server", ask{url: c.server() + "/Notifications/Admin", h: h, json: map[string]string{"Name": m.title, "Description": firstNonEmpty(m.text, m.title)}})
}

func sendKodi(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	call := func(method string, params ...any) (json.RawMessage, error) {
		body := map[string]any{"jsonrpc": "2.0", "id": 1, "method": method}
		if len(params) > 0 {
			body["params"] = params
		}
		_, msg, err := e.ask(ctx, "Kodi", ask{url: c.server(), basic: c.f("username") + ":" + c.f("password"), json: body})
		if err != nil {
			return nil, err
		}
		var said struct {
			Result json.RawMessage
			Error  *struct{ Message string }
		}
		if json.Unmarshal(msg, &said) != nil {
			return nil, errors.New("what answered isn't Kodi. Check the host, port and URL base")
		}
		if said.Error != nil {
			return nil, errors.New("Kodi says: " + cut(said.Error.Message, 200))
		}
		return said.Result, nil
	}
	if m.n.Event == "Test" {
		if _, err := call("JSONRPC.Version"); err != nil {
			return err
		}
	}
	if c.on("notify") {
		if _, err := call("GUI.ShowNotification", m.title, cut(firstNonEmpty(m.text, m.title), 500), "info", c.num("seconds")*1000); err != nil {
			return err
		}
	}
	if m.file == nil || !c.on("update") && !c.on("clean") {
		return nil
	}
	if !c.on("always") {
		got, err := call("Player.GetActivePlayers")
		if err != nil {
			return err
		}
		var on []struct{ Type string }
		_ = json.Unmarshal(got, &on)
		for _, p := range on {
			if p.Type == "video" {
				return nil // as Sonarr does: a scan can make playback stutter
			}
		}
	}
	if c.on("update") && m.file.what != "removed" {
		if _, err := call("VideoLibrary.Scan"); err != nil {
			return err
		}
	}
	if c.on("clean") && m.file.what != "added" {
		_, err := call("VideoLibrary.Clean")
		return err
	}
	return nil
}

// sendPlexScan asks Plex to look through one show's or film's folder. Only
// that: nothing about anyone's watching is touched.
func sendPlexScan(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	if e.plex == nil {
		return errors.New("Plex isn't connected to BackTrackarr yet")
	}
	places, err := e.plex.SectionFolders(ctx)
	if err != nil {
		return fmt.Errorf("Plex couldn't be reached: %w", errTryLater)
	}
	if m.file == nil {
		return nil // the Test: Plex answered
	}
	folder := strings.ReplaceAll(c.mapped(m.file.folder), `\`, "/")
	found := false
	for key, dirs := range places {
		for _, d := range dirs {
			d = strings.TrimRight(strings.ReplaceAll(d, `\`, "/"), "/")
			if folder == d || folder == "" || !strings.HasPrefix(folder, d+"/") {
				continue
			}
			found = true
			if err := e.plex.ScanFolder(ctx, key, folder); err != nil {
				return fmt.Errorf("Plex couldn't be reached: %w", errTryLater)
			}
		}
	}
	if !found {
		return errors.New("no Plex library holds " + cut(folder, 120) + ". If Plex uses another folder name, fill in Map paths")
	}
	return nil
}

func sendTrakt(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	t, ok := e.Sink("trakt").(*sinks.Trakt)
	if !ok || !t.Ready(ctx) {
		return errors.New("Trakt isn't connected. Connect it on Connections first")
	}
	if m.file == nil || m.file.what == "renamed" {
		return nil
	}
	if m.file.ids.Empty() || !m.file.movie && len(m.file.episodes) == 0 {
		return nil // nothing Trakt could match
	}
	if err := t.Collect(ctx, m.file.what == "added", m.file.movie, m.file.title, m.file.year, m.file.ids, m.file.episodes); err != nil {
		if sinks.StatusOf(err) == 0 || sinks.StatusOf(err) >= 500 || sinks.StatusOf(err) == 429 {
			return fmt.Errorf("Trakt couldn't be reached: %w", errTryLater)
		}
		return fmt.Errorf("Trakt refused it (%d)", sinks.StatusOf(err))
	}
	return nil
}

var synoindex = "/usr/syno/bin/synoindex"

func sendSynology(e *Engine, ctx context.Context, c NotifyConnection, m connMessage) error {
	if _, err := os.Stat(synoindex); err != nil {
		return errors.New("Synology's synoindex isn't here. BackTrackarr has to run on the NAS itself, without Docker")
	}
	if m.file == nil || !c.on("update") {
		return nil
	}
	run := func(flag, p string) error {
		if !path.IsAbs(p) {
			return nil
		}
		out, err := exec.CommandContext(ctx, synoindex, flag, p).CombinedOutput()
		if err != nil || len(bytes.TrimSpace(out)) > 0 {
			return errors.New("synoindex says: " + cut(strings.TrimSpace(firstNonEmpty(string(out), "it failed")), 200))
		}
		return nil
	}
	switch {
	case m.file.what == "renamed":
		return run("-R", m.file.folder)
	case len(m.file.files) == 0 && m.file.what == "removed":
		return run("-D", m.file.folder)
	}
	flag := map[string]string{"added": "-a", "removed": "-d"}[m.file.what]
	for _, f := range m.file.files {
		if err := run(flag, f); err != nil {
			return err
		}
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
