package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Updates for the *arr apps' containers. Each app is set to Ask me first,
// Automatic or Off. An update waits while the app downloads, imports or runs
// a task, the app's own backup is made first, and one app is updated at a time.

const (
	UpdateAsk  = "ask" // how every app starts
	UpdateAuto = "auto"
	UpdateOff  = "off"

	appUpdateSettingsKV = "appupdates|settings"
	appUpdateStateKV    = "appupdates|state"
	appUpdateEvery      = 6 * time.Hour
)

// These are shorter in tests.
var (
	appUpdatePoll = 3 * time.Second
	appBackupWait = 10 * time.Minute
	appReturnWait = 5 * time.Minute
)

// AppUpdateChoice is what was chosen for one app.
type AppUpdateChoice struct {
	Mode      string `json:"mode"`
	Container string `json:"container,omitempty"` // "2/sonarr" when picked by hand
}

// AppUpdate is one app on the App updates page.
type AppUpdate struct {
	Slot   string          `json:"slot"` // SONARR, RADARR_2
	Kind   string          `json:"kind"`
	Name   string          `json:"name"`
	Mode   string          `json:"-"`
	Chosen string          `json:"-"` // the container picked by hand
	Picks  []ContainerPick `json:"picks,omitempty"`

	Container string `json:"container,omitempty"` // "2/sonarr"
	Where     string `json:"where,omitempty"`     // "sonarr on media-1"
	Version   string `json:"version,omitempty"`
	Offered   string `json:"offered,omitempty"` // the newer version the app itself reports
	Digest    string `json:"digest,omitempty"`  // the newer image; "" is up to date
	Problem   string `json:"problem,omitempty"`
	Checked   int64  `json:"checked,omitempty"`

	Approved string `json:"approved,omitempty"` // the image someone said yes to
	Failed   string `json:"failed,omitempty"`   // the image that didn't work: not tried again by itself
	Doing    string `json:"-"`
	Waiting  string `json:"waiting,omitempty"` // what it waits for

	LastAt   int64  `json:"last_at,omitempty"`
	LastText string `json:"last_text,omitempty"`
	LastBad  bool   `json:"last_bad,omitempty"`
}

// ContainerPick is a container offered for an app.
type ContainerPick struct{ Ref, Label string }

// Ready: there is a newer image.
func (u AppUpdate) Ready() bool { return u.Digest != "" }

// Backup reports whether the app can back itself up before an update.
func (u AppUpdate) Backup() bool { return u.Kind != "bazarr" && u.Kind != "mylar" }

// wanted: the app has something new, so Automatic may go ahead. Bazarr and
// Mylar3 don't say in a way that can be relied on, so any newer image counts.
func (u AppUpdate) wanted() bool { return u.Offered != "" || !u.Backup() }

type updApp struct{ slot, kind, name, url, key string }

var updKinds = []string{"sonarr", "radarr", "whisparr", "lidarr", "readarr", "prowlarr", "bazarr", "mylar"}

var updAPI = map[string]string{"sonarr": "/api/v3", "radarr": "/api/v3", "whisparr": "/api/v3", "lidarr": "/api/v1", "readarr": "/api/v1", "prowlarr": "/api/v1"}

var updLabels = map[string]string{"sonarr": "Sonarr", "radarr": "Radarr", "whisparr": "Whisparr", "lidarr": "Lidarr", "readarr": "Readarr", "prowlarr": "Prowlarr", "bazarr": "Bazarr", "mylar": "Mylar3"}

func updApps() []updApp {
	var out []updApp
	for _, k := range updKinds {
		for n := 1; n <= 9; n++ {
			slot, name := strings.ToUpper(k), updLabels[k]
			if n > 1 {
				slot += "_" + strconv.Itoa(n)
				name += " " + strconv.Itoa(n)
			}
			u, key := strings.TrimRight(config.Value(slot+"_URL"), "/"), config.Value(slot+"_API_KEY")
			if u == "" || key == "" {
				continue
			}
			if own := config.Value(slot + "_NAME"); own != "" && !strings.EqualFold(own, k) {
				name = own
			}
			out = append(out, updApp{slot, k, name, u, key})
		}
	}
	return out
}

func (a updApp) call(ctx context.Context, method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	u := a.url + path
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	if a.kind == "mylar" {
		u += "&apikey=" + url.QueryEscape(a.key)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return err
	}
	if a.kind != "mylar" {
		req.Header.Set("X-Api-Key", a.key)
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := arrHTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) { // its text holds the address, and Mylar3's the key
			err = ue.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("%s answered %s", a.name, resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(out)
}

// version is the version the app runs now.
func (a updApp) version(ctx context.Context) (string, error) {
	switch a.kind {
	case "bazarr":
		var v struct {
			Data struct {
				V string `json:"bazarr_version"`
			} `json:"data"`
		}
		err := a.call(ctx, http.MethodGet, "/api/system/status", nil, &v)
		return v.Data.V, err
	case "mylar":
		var v struct {
			Data struct {
				V string `json:"current_version"`
			} `json:"data"`
		}
		err := a.call(ctx, http.MethodGet, "/api?cmd=getVersion", nil, &v)
		return truncate(v.Data.V, 12), err
	}
	var v struct{ Version string }
	err := a.call(ctx, http.MethodGet, updAPI[a.kind]+"/system/status", nil, &v)
	return v.Version, err
}

// offered is the newer version the app itself knows of, "" for none.
func (a updApp) offered(ctx context.Context, now string) (string, error) {
	if updAPI[a.kind] == "" {
		return "", nil
	}
	var l []struct {
		Version   string `json:"version"`
		Installed bool   `json:"installed"`
	}
	if err := a.call(ctx, http.MethodGet, updAPI[a.kind]+"/update", nil, &l); err != nil {
		return "", err
	}
	if len(l) == 0 || l[0].Installed || l[0].Version == now { // newest first
		return "", nil
	}
	return l[0].Version, nil
}

// busy says what the app is in the middle of, "" when it can be restarted.
func (a updApp) busy(ctx context.Context) (string, error) {
	api := updAPI[a.kind]
	if api == "" {
		return "", nil
	}
	var cmds []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	if err := a.call(ctx, http.MethodGet, api+"/command", nil, &cmds); err != nil {
		return "", err
	}
	for _, c := range cmds {
		if c.Status == "started" {
			return "to finish a task", nil
		}
	}
	if a.kind == "prowlarr" { // has no queue
		return "", nil
	}
	var q struct {
		Records []struct {
			Status string `json:"status"`
			State  string `json:"trackedDownloadState"`
		} `json:"records"`
	}
	if err := a.call(ctx, http.MethodGet, api+"/queue?page=1&pageSize=1000", nil, &q); err != nil {
		return "", err
	}
	loading := 0
	for _, r := range q.Records {
		switch {
		case strings.EqualFold(r.State, "importing"):
			return "to finish importing", nil
		case strings.EqualFold(r.Status, "downloading"):
			loading++
		}
	}
	if loading > 0 {
		return "for " + plural(loading, "download") + " to finish", nil
	}
	return "", nil
}

// backup has the app back itself up, and waits until it has.
func (a updApp) backup(ctx context.Context) error {
	api := updAPI[a.kind]
	if api == "" {
		return nil
	}
	type command struct {
		ID     int    `json:"id"`
		Status string `json:"status"`
	}
	var c command
	if err := a.call(ctx, http.MethodPost, api+"/command", map[string]string{"name": "Backup"}, &c); err != nil {
		return err
	}
	for end := time.Now().Add(appBackupWait); time.Now().Before(end); {
		switch c.Status {
		case "completed":
			return nil
		case "failed", "aborted", "cancelled", "orphaned":
			return errors.New("the backup " + c.Status)
		}
		if err := sleepCtx(ctx, appUpdatePoll); err != nil {
			return err
		}
		if err := a.call(ctx, http.MethodGet, api+"/command/"+strconv.Itoa(c.ID), nil, &c); err != nil {
			return err
		}
	}
	return errors.New("the backup took too long")
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// matchContainer finds an app's container. It never guesses: with more than
// one that fits, the page asks.
func matchContainer(a updApp, alone bool, all []runningContainer) (best *runningContainer, picks []runningContainer) {
	u, err := url.Parse(a.url)
	if err != nil {
		return nil, nil
	}
	port, _ := strconv.Atoi(u.Port())
	host := strings.ToLower(u.Hostname())
	top, tied := 0, false
	for i, c := range all {
		image := c.Image
		if j := strings.LastIndex(image, "/"); j >= 0 {
			image = image[j+1:]
		}
		if !strings.Contains(strings.ToLower(image+" "+c.Name+" "+c.Service), a.kind) {
			continue
		}
		picks = append(picks, c)
		score := 0
		if strings.EqualFold(host, c.Name) || strings.EqualFold(host, c.Service) {
			score = 4
		}
		for _, p := range c.Ports {
			if port > 0 && p == port {
				score += 2
				if c.EnvHost != "" && c.EnvHost == host {
					score++
				}
			}
		}
		if score > top {
			best, top, tied = &all[i], score, false
		} else if score == top {
			tied = true
		}
	}
	if top > 0 && !tied {
		return best, picks
	}
	if top == 0 && alone && len(picks) == 1 { // behind a web address, or on the host's own network
		return &picks[0], picks
	}
	return nil, picks
}

func (e *Engine) updateChoices(ctx context.Context) map[string]AppUpdateChoice {
	m := map[string]AppUpdateChoice{}
	if v, _ := e.st.GetKV(ctx, appUpdateSettingsKV); v != "" {
		_ = json.Unmarshal([]byte(v), &m)
	}
	return m
}

func (e *Engine) updateStates(ctx context.Context) map[string]AppUpdate {
	m := map[string]AppUpdate{}
	if v, _ := e.st.GetKV(ctx, appUpdateStateKV); v != "" {
		_ = json.Unmarshal([]byte(v), &m)
	}
	return m
}

// editUpdate changes what is kept about one app.
func (e *Engine) editUpdate(ctx context.Context, slot string, fn func(*AppUpdate)) {
	e.updMu.Lock()
	defer e.updMu.Unlock()
	m := e.updateStates(ctx)
	u := m[slot]
	u.Slot = slot
	fn(&u)
	m[slot] = u
	b, _ := json.Marshal(m)
	if err := e.st.SetKV(ctx, appUpdateStateKV, string(b)); err != nil {
		e.log.Warn("app updates not saved", "err", err)
	}
}

// AppUpdates is every connected *arr app with its choice and what is known.
func (e *Engine) AppUpdates(ctx context.Context) []AppUpdate {
	e.updMu.Lock()
	states, choices := e.updateStates(ctx), e.updateChoices(ctx)
	slot, doing := e.updSlot, e.updDoing
	e.updMu.Unlock()
	var out []AppUpdate
	for _, a := range updApps() {
		u := states[a.slot]
		u.Slot, u.Kind, u.Name, u.Mode = a.slot, a.kind, a.name, modeOf(choices[a.slot].Mode)
		u.Chosen = choices[a.slot].Container
		if slot == a.slot {
			u.Doing = doing
		}
		out = append(out, u)
	}
	return out
}

func modeOf(s string) string {
	if s == UpdateAuto || s == UpdateOff {
		return s
	}
	return UpdateAsk
}

// SetAppUpdate saves an app's choice. An empty container finds it by itself.
func (e *Engine) SetAppUpdate(ctx context.Context, slot string, c AppUpdateChoice) error {
	known := false
	for _, a := range updApps() {
		known = known || a.slot == slot
	}
	if !known {
		return errors.New("that app isn't connected")
	}
	c.Mode = modeOf(c.Mode)
	e.updMu.Lock()
	m := e.updateChoices(ctx)
	moved := m[slot].Container != c.Container
	m[slot] = c
	b, _ := json.Marshal(m)
	err := e.st.SetKV(ctx, appUpdateSettingsKV, string(b))
	e.updMu.Unlock()
	if err != nil {
		return err
	}
	e.editUpdate(ctx, slot, func(u *AppUpdate) {
		if c.Mode == UpdateOff || moved {
			u.Approved, u.Waiting = "", ""
		}
		if moved { // what was found belongs to the other container
			u.Digest, u.Container, u.Where, u.Failed = "", "", "", ""
		}
	})
	return nil
}

// ApproveUpdate says yes to the update found for an app, or takes it back.
func (e *Engine) ApproveUpdate(ctx context.Context, slot string, yes bool) error {
	for _, u := range e.AppUpdates(ctx) {
		if u.Slot != slot {
			continue
		}
		if yes && (!u.Ready() || u.Mode == UpdateOff) {
			return errors.New("there is no update ready for " + u.Name)
		}
		e.editUpdate(ctx, slot, func(s *AppUpdate) {
			s.Approved, s.Waiting = "", ""
			if yes {
				s.Approved = s.Digest
			}
		})
		if yes {
			go e.runAppUpdates(e.ctx)
		}
		return nil
	}
	return errors.New("that app isn't connected")
}

// CheckAppUpdates looks for newer images for every app that isn't Off.
func (e *Engine) CheckAppUpdates(ctx context.Context) error {
	p, err := e.portainer(ctx)
	if err != nil {
		return err
	}
	all, down, err := p.containers(ctx)
	if err != nil {
		return err
	}
	apps, choices := updApps(), e.updateChoices(ctx)
	kinds, claimed := map[string]int{}, map[string]int{}
	for _, a := range apps {
		kinds[a.kind]++
	}
	found, offers := map[string]*runningContainer{}, map[string][]runningContainer{}
	for _, a := range apps {
		c, picks := matchContainer(a, kinds[a.kind] == 1, all)
		if want := choices[a.slot].Container; want != "" {
			c = nil
			for i := range all {
				if all[i].Ref() == want {
					c = &all[i]
				}
			}
		}
		found[a.slot], offers[a.slot] = c, picks
		if c != nil {
			claimed[c.Ref()]++
		}
	}
	for _, a := range apps {
		ch := choices[a.slot]
		if modeOf(ch.Mode) == UpdateOff {
			continue
		}
		u := AppUpdate{Checked: time.Now().Unix()}
		for _, c := range offers[a.slot] {
			u.Picks = append(u.Picks, ContainerPick{c.Ref(), c.Name + " on " + c.EnvName})
		}
		c := found[a.slot]
		var verr error
		if u.Version, verr = a.version(ctx); verr == nil {
			u.Offered, verr = a.offered(ctx, u.Version)
		}
		switch {
		case c != nil && claimed[c.Ref()] > 1:
			u.Problem = "Two apps point at the container " + c.Name + ". Choose the right one for each."
		case c == nil && ch.Container != "":
			u.Problem = "The container you chose isn't running any more. Choose it again."
		case c == nil && len(offers[a.slot]) > 0:
			u.Problem = "More than one container could be this app. Choose the right one."
		case c == nil:
			u.Problem = "Portainer has no running container for this app."
			if len(down) > 0 {
				u.Problem = "Not found. Portainer can't reach " + strings.Join(down, ", ") + "."
			}
		default:
			u.Container, u.Where = c.Ref(), c.Name+" on "+c.EnvName
			if why := sharesNetwork(*c, all); why != "" {
				u.Problem = why
				break
			}
			d, err := p.newerImage(ctx, *c)
			if err != nil {
				u.Problem = upperFirst(err.Error()) + "."
			}
			u.Digest = d
		}
		if verr != nil && u.Problem == "" {
			u.Problem = a.name + " didn't answer, so it won't be updated until it does."
		}
		e.editUpdate(ctx, a.slot, func(s *AppUpdate) {
			s.Picks, s.Container, s.Where, s.Version, s.Offered = u.Picks, u.Container, u.Where, u.Version, u.Offered
			s.Digest, s.Problem, s.Checked = u.Digest, u.Problem, u.Checked
			if s.Approved != s.Digest {
				s.Approved, s.Waiting = "", "" // that yes was for another image
			}
		})
		if u.Digest != "" && u.Problem == "" && modeOf(ch.Mode) == UpdateAsk && u.wantedBy(a.kind) {
			what := "A newer version is ready."
			if u.Offered != "" {
				what = "Version " + u.Offered + " is out, and a newer container is ready. It runs " + u.Version + " now."
			}
			e.notifyOnce(ctx, "appupdate|"+a.slot+"|"+u.Digest, Notice{Event: "app_update", Title: a.name + " has an update", URL: "/updates",
				Description: what + " Nothing changes until you press Update.", At: time.Now()})
		}
	}
	return nil
}

func (u AppUpdate) wantedBy(kind string) bool { u.Kind = kind; return u.wanted() }

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// sharesNetwork: swapping such a container would cut another one off.
func sharesNetwork(c runningContainer, all []runningContainer) string {
	if strings.HasPrefix(c.Network, "container:") {
		return "It uses another container's network (a VPN, perhaps), so update it by hand."
	}
	for _, o := range all {
		if o.Env == c.Env && (o.Network == "container:"+c.ID || o.Network == "container:"+c.Name) {
			return "The container " + o.Name + " uses its network, so update it by hand."
		}
	}
	return ""
}

// runAppUpdates does the updates that may go ahead, one at a time.
func (e *Engine) runAppUpdates(ctx context.Context) {
	if !e.updRun.TryLock() {
		return
	}
	defer e.updRun.Unlock()
	defer e.updating("", "")
	for {
		next := ""
		for _, u := range e.AppUpdates(ctx) {
			if !u.Ready() || u.Problem != "" || u.Mode == UpdateOff || e.updTried[u.Slot] {
				continue
			}
			if u.Approved == u.Digest || u.Mode == UpdateAuto && u.wanted() && u.Failed != u.Digest {
				next = u.Slot
				break
			}
		}
		if next == "" || ctx.Err() != nil {
			e.updTried = nil
			return
		}
		if e.updTried == nil {
			e.updTried = map[string]bool{}
		}
		e.updTried[next] = true // once each per round
		e.updateApp(ctx, next)
	}
}

func (e *Engine) updating(slot, what string) {
	e.updMu.Lock()
	e.updSlot, e.updDoing = slot, what
	e.updMu.Unlock()
}

func (e *Engine) updateApp(ctx context.Context, slot string) {
	var a updApp
	for _, x := range updApps() {
		if x.slot == slot {
			a = x
		}
	}
	e.updMu.Lock()
	st := e.updateStates(ctx)[slot]
	e.updMu.Unlock()
	if a.slot == "" {
		return
	}
	e.updating(slot, "Checking that it isn't busy")
	wait := func(why string) { e.editUpdate(ctx, slot, func(u *AppUpdate) { u.Waiting = why }) }
	why, err := a.busy(ctx)
	if err != nil {
		wait("for it to answer")
		return
	}
	if why != "" {
		wait(why)
		return
	}
	wait("")
	fail := func(what string) {
		e.log.Warn("app update failed", "app", a.name, "why", what)
		e.editUpdate(ctx, slot, func(u *AppUpdate) {
			u.Failed, u.Approved, u.LastAt, u.LastText, u.LastBad = u.Digest, "", time.Now().Unix(), what, true
		})
		e.Notify(Notice{Event: "app_update", Title: a.name + " wasn't updated", URL: "/updates", Description: what, At: time.Now(), Color: 0xf85149})
	}
	p, err := e.portainer(ctx)
	if err != nil {
		wait("for Portainer")
		return
	}
	all, _, err := p.containers(ctx)
	if err != nil {
		wait("for Portainer to answer")
		return
	}
	var c *runningContainer
	for i := range all {
		if all[i].Ref() == st.Container {
			c = &all[i]
		}
	}
	if c == nil {
		fail("Its container isn't running any more. Nothing was changed.")
		return
	}
	if why := sharesNetwork(*c, all); why != "" {
		fail(why + " Nothing was changed.")
		return
	}
	// It may have been updated by hand since the last look.
	e.updating(slot, "Looking up the newest image")
	d, err := p.newerImage(ctx, *c)
	if err != nil {
		wait("for its newest image to be found")
		return
	}
	if d != st.Digest {
		e.editUpdate(ctx, slot, func(u *AppUpdate) { u.Digest, u.Approved, u.Checked = d, "", time.Now().Unix() })
		return
	}
	if v, err := a.version(ctx); err == nil {
		st.Version = v
	}
	if u := (AppUpdate{Kind: a.kind}); u.Backup() {
		e.updating(slot, "Backing up "+a.name+" first")
		if err := a.backup(ctx); err != nil {
			if ctx.Err() == nil {
				fail(a.name + " couldn't be backed up first (" + err.Error() + "). Nothing was changed.")
			}
			return
		}
	}
	e.updating(slot, "Getting the new version and restarting "+a.name)
	e.log.Info("updating app", "app", a.name, "container", c.Name, "server", c.EnvName)
	// A shutdown of this app mustn't cut Portainer off halfway.
	bg := context.WithoutCancel(ctx)
	if err := p.recreate(bg, *c); err != nil {
		fail(upperFirst(err.Error()) + ". Check " + a.name + " in Portainer: it puts the old container back when a new one won't start.")
		return
	}
	e.updating(slot, "Waiting for "+a.name+" to come back")
	now := ""
	for end := time.Now().Add(appReturnWait); time.Now().Before(end); {
		if now, err = a.version(bg); err == nil {
			break
		}
		if sleepCtx(ctx, appUpdatePoll) != nil {
			break
		}
	}
	if err != nil {
		fail(a.name + "'s container was updated, but " + a.name + " hasn't answered since. Open Portainer and read its log.")
		return
	}
	text := "Updated from " + st.Version + " to " + now + "."
	if now == st.Version {
		text = "Its container was renewed. " + a.name + " itself is still " + now + "."
	}
	e.editUpdate(bg, slot, func(u *AppUpdate) {
		u.Digest, u.Approved, u.Failed, u.Offered, u.Version = "", "", "", "", now
		u.LastAt, u.LastText, u.LastBad = time.Now().Unix(), text, false
	})
	e.Notify(Notice{Event: "app_update", Title: a.name + " was updated", URL: "/updates", Description: text, At: time.Now()})
}

// RunAppUpdates checks every six hours, and every five minutes tries the
// updates that were waiting for an app to be free.
func (e *Engine) RunAppUpdates(ctx context.Context) {
	var last time.Time
	for {
		if e.PortainerSet() && len(updApps()) > 0 {
			if time.Since(last) >= appUpdateEvery {
				last = time.Now()
				if err := e.CheckAppUpdates(ctx); err != nil {
					e.log.Warn("app updates not checked", "err", err)
				}
			}
			e.runAppUpdates(ctx)
		}
		if sleepCtx(ctx, 5*time.Minute) != nil {
			return
		}
	}
}
