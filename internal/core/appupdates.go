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
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Updates for everything Portainer runs. Each stack, or container outside of
// one, is set to Automatic, Ask me first or Off, and one is updated at a time.
// This file has the containers; stackupdates.go the stacks; updatecare.go and
// updatedb.go what some of them need besides. For the connected
// *arr apps an update also waits while the app downloads, imports or runs a
// task, and the app's own backup is made first.

const (
	UpdateAsk  = "ask"
	UpdateAuto = "auto" // how every app starts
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
	// Seen: chosen since automatic is the normal setting, or asked about it.
	Seen bool `json:"seen,omitempty"`
}

// AppUpdate is one app on the App updates page.
type AppUpdate struct {
	Slot   string          `json:"slot"` // SONARR, RADARR_2
	Kind   string          `json:"kind"`
	Name   string          `json:"name"`
	Mode   string          `json:"-"`
	Own    bool            `json:"-"` // someone chose the mode
	Old    bool            `json:"-"` // and did so before automatic was the normal setting
	Chosen string          `json:"-"` // the container picked by hand
	Picks  []ContainerPick `json:"picks,omitempty"`

	// From Portainer.
	Server  string `json:"server,omitempty"`
	Stack   string `json:"stack,omitempty"`
	Image   string `json:"image,omitempty"` // its image's name and tag
	State   string `json:"state,omitempty"` // "running", "exited"
	Link    string `json:"link,omitempty"`  // its page in Portainer
	Built   int64  `json:"built,omitempty"` // for images that don't tell their version
	Latest  string `json:"latest,omitempty"`
	LBuilt  int64  `json:"lbuilt,omitempty"`
	ByHand  string `json:"by_hand,omitempty"` // why it can't be updated from here
	DB      string `json:"db,omitempty"`      // which kind of database it is
	Major   string `json:"major,omitempty"`   // a database's major version, and the newer image's
	LMajor  string `json:"lmajor,omitempty"`
	Blocked string `json:"blocked,omitempty"` // why this newer image can't be used
	Swap    string `json:"swap,omitempty"`    // the image being swapped in, kept in case this app restarts

	StackSlot string   `json:"stack_slot,omitempty"` // the stack it is updated with
	Missing   []string `json:"missing,omitempty"`    // for a stack: in its file, but not on the server
	Git       bool     `json:"git,omitempty"`        // for a stack: its file comes from Git

	Container string `json:"container,omitempty"` // "2/sonarr"
	Where     string `json:"where,omitempty"`     // "sonarr on media-1"
	Version   string `json:"version,omitempty"`
	Offered   string `json:"offered,omitempty"` // the newer version the app itself reports
	Digest    string `json:"digest,omitempty"`  // the newer image; "" is up to date
	Problem   string `json:"problem,omitempty"`
	Checked   int64  `json:"checked,omitempty"`

	Approved string `json:"approved,omitempty"` // the image someone said yes to
	Failed   string `json:"failed,omitempty"`   // the image that didn't work: not tried again by itself
	Hold     string `json:"hold,omitempty"`     // what someone accepts by saying yes after it was left alone
	Anyway   string `json:"anyway,omitempty"`   // what someone did accept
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
func (u AppUpdate) Backup() bool { return updAPI[u.Kind] != "" }

// askAgain: the yes was for an older build than the newest there is now, so
// it doesn't count for that one, and the page says so.
func (u *AppUpdate) askAgain() {
	u.LastAt, u.LastBad = time.Now().Unix(), true
	u.LastText = "Not updated yet: an even newer build came out since the last check. Press Update again to get it."
}

// CanUpdate: there is a newer image, and nothing in the way of using it.
func (u AppUpdate) CanUpdate() bool {
	return u.Ready() && u.Problem == "" && u.ByHand == "" && u.Blocked == "" && u.Mode != UpdateOff && (u.State == "" || u.State == "running")
}

// wanted: the app has something new, so Automatic may go ahead. Bazarr and
// Mylar3 don't say in a way that can be relied on, so any newer image counts.
func (u AppUpdate) wanted() bool {
	return u.Offered != "" || !u.Backup() && (u.Version == "" || u.Latest == "" || u.Latest != u.Version)
}

// Wanted is for the page: is this more than the same version rebuilt?
func (u AppUpdate) Wanted() bool { return u.wanted() }

// containerKind is every container that isn't one of the connected *arr apps.
const containerKind = "container"

func isPortainer(image string) bool {
	_, repo, _ := splitImage(image)
	return strings.HasPrefix(repo, "portainer/")
}

// isAgent: Portainer's own helper on a server.
func isAgent(image string) bool {
	_, repo, _ := splitImage(image)
	return repo == "portainer/agent"
}

// byHand says why a container can't be updated from here, "" when it can.
func byHand(c runningContainer, l imageLook, all []runningContainer) string {
	switch {
	case isPortainer(c.Image):
		return "This is Portainer's own. Upgrade it on its server; see the top of this page."
	case c.Swarm:
		return "It belongs to a Docker Swarm service. Update the service in Portainer."
	case l.Remove:
		return "It deletes itself when it stops, so it can't be swapped."
	}
	return sharesNetwork(c, all)
}

// PortainerPart is Portainer itself, or its agent on one server.
type PortainerPart struct {
	Name    string `json:"name"`
	Agent   bool   `json:"agent,omitempty"`
	Version string `json:"version,omitempty"`
	Latest  string `json:"latest,omitempty"`
	Ready   bool   `json:"ready,omitempty"`
	Note    string `json:"note,omitempty"`
}

const portainerPartsKV = "appupdates|portainer"

// PortainerParts is what the last check found about Portainer and its agents.
func (e *Engine) PortainerParts(ctx context.Context) []PortainerPart {
	var l []PortainerPart
	if v, _ := e.st.GetKV(ctx, portainerPartsKV); v != "" {
		_ = json.Unmarshal([]byte(v), &l)
	}
	return l
}

func portainerParts(now, newer string, servers []portainerServer) []PortainerPart {
	me := PortainerPart{Name: "Portainer server", Version: now, Latest: firstNonEmpty(newer, now), Ready: newer != ""}
	if me.Ready {
		me.Note = "Upgrade this first, then the agents."
	}
	out := []PortainerPart{me}
	for _, s := range servers {
		p := PortainerPart{Name: s.Name, Agent: true, Version: s.Agent, Latest: me.Latest}
		switch {
		case !s.HasOne:
			p.Latest, p.Note = "", "Portainer reaches this one directly, so it has no agent."
		case s.Agent == "":
			p.Note = "Portainer doesn't know which version its agent is."
		default:
			p.Ready = olderVersion(s.Agent, me.Latest)
			if p.Ready && me.Ready && !olderVersion(s.Agent, now) {
				p.Note = "Upgrade the Portainer server first."
			}
		}
		if s.Down {
			p.Note = strings.TrimSpace("Portainer can't reach this server now. " + p.Note)
		}
		out = append(out, p)
	}
	return out
}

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
	case containerKind:
		return "", nil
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
		if !c.running() {
			continue
		}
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
		u.Slot, u.Kind, u.Name, u.Chosen = a.slot, a.kind, a.name, choices[a.slot].Container
		u.choose(choices[a.slot])
		out = append(out, u)
	}
	// Then every other container, by name.
	var rest []AppUpdate
	for k, u := range states {
		if u.Kind == containerKind && !isAgent(u.Image) {
			u.Slot = k
			u.choose(choices[k])
			rest = append(rest, u)
		}
	}
	sort.Slice(rest, func(i, j int) bool {
		if a, b := strings.ToLower(rest[i].Name), strings.ToLower(rest[j].Name); a != b {
			return a < b
		}
		return rest[i].Slot < rest[j].Slot
	})
	out = append(out, rest...)
	for i := range out {
		if out[i].Slot == slot {
			out[i].Doing = doing
		}
	}
	return out
}

func modeOf(s string) string {
	if s == UpdateAsk || s == UpdateOff {
		return s
	}
	return UpdateAuto
}

func (u *AppUpdate) choose(c AppUpdateChoice) {
	u.Mode, u.Own = modeOf(c.Mode), c.Mode != ""
	u.Old = u.Own && !c.Seen
	if u.ByHand != "" && u.Mode == UpdateAuto { // it can only tell
		u.Mode = UpdateAsk
	}
}

// SetAppUpdate saves an app's choice. An empty container finds it by itself.
func (e *Engine) SetAppUpdate(ctx context.Context, slot string, c AppUpdateChoice) error {
	known := false
	c.Mode = modeOf(c.Mode)
	units := e.UpdateUnits(ctx)
	for _, a := range e.AppUpdates(ctx) { // an app in a stack still has its own container to pick
		if a.StackSlot != "" {
			units = append(units, UpdateUnit{AppUpdate: a})
		}
	}
	for _, u := range units {
		if u.Slot != slot {
			continue
		}
		known = true
		if u.Kind == containerKind || u.IsStack() {
			c.Container = ""
		}
	}
	if !known {
		return errors.New("that app isn't there any more")
	}
	e.updMu.Lock()
	m := e.updateChoices(ctx)
	was := m[slot]
	moved := was.Container != c.Container
	c.Seen = was.Seen || was.Mode != c.Mode // picking a container is no answer about the mode
	m[slot] = c
	b, _ := json.Marshal(m)
	err := e.st.SetKV(ctx, appUpdateSettingsKV, string(b))
	e.updMu.Unlock()
	if err != nil {
		return err
	}
	e.editUpdate(ctx, slot, func(u *AppUpdate) {
		u.Waiting = ""
		if c.Mode == UpdateOff || moved {
			u.Approved, u.Anyway = "", ""
		}
		if moved { // what was found belongs to the other container
			u.Digest, u.Container, u.Where, u.Failed = "", "", "", ""
		}
	})
	return nil
}

// ApproveUpdate says yes to the update found for an app, or takes it back.
func (e *Engine) ApproveUpdate(ctx context.Context, slot string, yes bool) error {
	for _, u := range e.UpdateUnits(ctx) {
		if u.Slot != slot {
			continue
		}
		if yes && !u.CanUpdate() && !u.CanRedeploy() {
			return errors.New("there is no update ready for " + u.Name)
		}
		e.editUpdate(ctx, slot, func(s *AppUpdate) {
			s.Approved, s.Waiting, s.Anyway = "", "", ""
			if yes {
				s.Anyway = u.Hold
				s.Approved = firstNonEmpty(u.Digest, redeployOnly)
				if u.CanRedeploy() {
					s.Approved = redeployOnly
				}
			}
		})
		if yes {
			go e.runAppUpdates(e.ctx)
		}
		return nil
	}
	return errors.New("that app isn't connected")
}

// UpdateCheck says how the last look at Portainer went.
type UpdateCheck struct {
	Running bool
	Problem string // why it couldn't look
	Cert    string // the certificate to trust, when that is why
}

func (e *Engine) UpdateCheckState() UpdateCheck {
	e.updMu.Lock()
	defer e.updMu.Unlock()
	return e.updCheck
}

// CheckAppUpdates looks at every container Portainer has: which version it
// runs, and whether there is a newer one.
func (e *Engine) CheckAppUpdates(ctx context.Context) error {
	if !e.updLook.TryLock() {
		return nil // someone else is looking
	}
	defer e.updLook.Unlock()
	set := func(c UpdateCheck) { e.updMu.Lock(); e.updCheck = c; e.updMu.Unlock() }
	set(UpdateCheck{Running: true})
	err := e.checkAppUpdates(ctx)
	var end UpdateCheck
	var own *ErrOwnCert
	switch {
	case errors.As(err, &own):
		end.Cert = own.Fingerprint
	case err != nil:
		end.Problem = plainPortainerError(err)
	}
	set(end)
	return err
}

func (e *Engine) checkAppUpdates(ctx context.Context) error {
	p, err := e.portainer(ctx)
	if err != nil {
		return err
	}
	all, servers, err := p.everything(ctx)
	if err != nil {
		return err
	}
	stacks, serr := p.stacks(ctx)
	if serr != nil { // never take a stack for loose containers
		return serr
	}
	inStacks(all, stacks)
	var down []string
	gone := map[int]bool{}
	for _, s := range servers {
		if s.Down && s.Docker {
			down = append(down, s.Name)
			gone[s.ID] = true
		}
	}
	e.updMu.Lock()
	apps, choices, before := updApps(), e.updateChoices(ctx), e.updateStates(ctx)
	e.updMu.Unlock()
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
				if all[i].Ref() == want && all[i].running() {
					c = &all[i]
				}
			}
		}
		found[a.slot], offers[a.slot] = c, picks
		if c != nil {
			claimed[c.Ref()]++
		}
	}
	// Every container once, a few at a time. Many share an image, so each
	// name is looked up once per server.
	looks := make([]AppUpdate, len(all))
	var names sync.Map
	newest := func(ctx context.Context, env int, ref string) (string, error) {
		f, _ := names.LoadOrStore(strconv.Itoa(env)+" "+ref, sync.OnceValues(func() (string, error) { return p.newest(ctx, env, ref) }))
		return f.(func() (string, error))()
	}
	known := map[string]AppUpdate{} // versions already looked up, by image
	for _, u := range before {
		if u.Digest != "" && (u.Latest != "" || u.LBuilt != 0) {
			known[u.Image+"@"+u.Digest] = u
		}
	}
	turn := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			turn <- struct{}{}
			defer func() { <-turn }()
			looks[i] = e.lookAt(ctx, p, all[i], all, newest, known)
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	byRef := map[string]AppUpdate{}
	for i, c := range all {
		byRef[c.Ref()] = looks[i]
	}

	next := map[string]AppUpdate{}
	for _, a := range apps {
		ch, c := choices[a.slot], found[a.slot]
		u := AppUpdate{Checked: time.Now().Unix()}
		if c != nil {
			u = byRef[c.Ref()]
		}
		for _, c := range offers[a.slot] {
			u.Picks = append(u.Picks, ContainerPick{c.Ref(), c.Name + " on " + c.EnvName})
		}
		u.Slot, u.Kind, u.Name = a.slot, a.kind, a.name
		v, verr := a.version(ctx)
		if verr == nil {
			u.Version = v
			u.Offered, verr = a.offered(ctx, v)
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
		case verr != nil && u.Problem == "":
			u.Problem = a.name + " didn't answer, so it won't be updated until it does."
		}
		next[a.slot] = u
	}
	for i, c := range all {
		if claimed[c.Ref()] == 0 {
			next[c.Ref()] = looks[i]
		}
	}
	for k, u := range before { // a server that is off for now keeps its place
		env, _, _ := strings.Cut(k, "/")
		if id, err := strconv.Atoi(env); err == nil && (u.Kind == containerKind || u.Kind == stackKind) && gone[id] && claimed[k] == 0 {
			u.Problem = "Portainer can't reach " + u.Server + " now."
			next[k] = u
		}
	}
	e.stackStates(ctx, p, stacks, all, servers, next)

	e.updMu.Lock()
	cur := e.updateStates(ctx) // approvals may have changed meanwhile
	dropped := map[string]bool{}
	for k, u := range next {
		s := cur[k]
		u.Failed, u.LastAt, u.LastText, u.LastBad, u.Swap = s.Failed, s.LastAt, s.LastText, s.LastBad, s.Swap
		if u.Digest != "" && s.Approved == u.Digest { // that yes was for this image
			u.Approved, u.Waiting, u.Anyway = s.Approved, s.Waiting, s.Anyway
		}
		if u.Digest != "" && s.Failed == u.Digest {
			u.Hold = s.Hold
		}
		if s.Approved == redeployOnly && u.Digest == "" {
			u.Approved, u.Waiting = s.Approved, s.Waiting
		}
		// An update under way tells how it went by itself.
		dropped[k] = s.Approved != "" && u.Approved == "" && u.Digest != "" && k != e.updSlot
		next[k] = u
	}
	b, _ := json.Marshal(next)
	err = e.st.SetKV(ctx, appUpdateStateKV, string(b))
	e.updMu.Unlock()
	if err != nil {
		return err
	}
	e.finishSwaps(ctx, next)
	for _, u := range e.UpdateUnits(ctx) {
		if dropped[u.Slot] && !u.due() { // due: it goes ahead by itself anyway
			e.editUpdate(ctx, u.Slot, func(s *AppUpdate) {
				if s.Approved == "" { // unless they said yes again just now
					s.askAgain()
				}
			})
		}
	}

	parts := e.PortainerParts(ctx)
	if now, newer, err := p.ownVersion(ctx); err == nil {
		parts = portainerParts(now, newer, servers)
		b, _ := json.Marshal(parts)
		_ = e.st.SetKV(ctx, portainerPartsKV, string(b))
	}
	e.announceUpdates(ctx, e.UpdateUnits(ctx), parts)
	return nil
}

// lookAt is one container: what it runs, and what it could.
func (e *Engine) lookAt(ctx context.Context, p *portainer, c runningContainer, all []runningContainer,
	newest func(context.Context, int, string) (string, error), known map[string]AppUpdate) AppUpdate {
	u := AppUpdate{Slot: c.Ref(), Kind: containerKind, Name: c.Name, Container: c.Ref(), Where: c.Name + " on " + c.EnvName, Server: c.EnvName, Stack: c.Stack, StackSlot: c.StackSlot,
		State: firstNonEmpty(c.State, "running"), Checked: time.Now().Unix(),
		Link: p.base + "/#!/" + strconv.Itoa(c.Env) + "/docker/containers/" + c.ID}
	l, err := p.look(ctx, c, newest)
	u.Image, u.Version, u.Built, u.Digest = l.Ref, l.Version, l.Built, l.Newer
	named := c
	named.Image = l.Ref
	u.ByHand, u.DB = byHand(named, l, all), dbKind(l.Ref, l.like)
	if u.DB != "" {
		u.Major = dbMajor(u.DB, l.Ref, l.like)
	}
	if err != nil {
		u.Problem = upperFirst(err.Error()) + "."
	}
	switch k, ok := known[u.Image+"@"+u.Digest]; {
	case u.Digest == "" && err == nil:
		u.Latest, u.LBuilt = u.Version, u.Built
	case u.Digest != "" && ok && (u.DB == "" || k.LMajor != ""):
		u.Latest, u.LBuilt, u.LMajor = k.Latest, k.LBuilt, k.LMajor
	case u.Digest != "":
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		var im imageConfig
		if err := whenFree(cctx, func() (err error) { im, err = registryImage(cctx, l.Ref, u.Digest, l.like); return }); err == nil {
			u.Latest, u.LBuilt, u.LMajor = im.version(l.Ref), im.built(), dbMajor(u.DB, l.Ref, im)
		} else if have, im, lerr := p.localImage(cctx, c.Env, l.Ref); lerr == nil && slices.Contains(have, u.Digest) { // a private one, downloaded just now
			u.Latest, u.LBuilt, u.LMajor = im.version(l.Ref), im.built(), dbMajor(u.DB, l.Ref, im)
		} else {
			e.log.Debug("newest version not read", "image", l.Ref, "err", err)
		}
		cancel()
	}
	u.Blocked = u.newMajor()
	return u
}

// announceUpdates sends a notice for each update that is new since last time.
// Many at once, as on the first look, share one.
func (e *Engine) announceUpdates(ctx context.Context, apps []UpdateUnit, parts []PortainerPart) {
	type news struct{ name, line, text string }
	var l []news
	fresh := func(key string) bool {
		if v, _ := e.st.GetKV(ctx, notifySentKey+key); v != "" {
			return false
		}
		_ = e.st.SetKV(ctx, notifySentKey+key, strconv.FormatInt(time.Now().Unix(), 10))
		return true
	}
	to := func(from, v string) string {
		if v == "" || v == from {
			return "a newer build"
		}
		if from == "" {
			return v
		}
		return from + " to " + v
	}
	for _, p := range parts {
		if !p.Ready || !fresh("updateready|portainer|"+p.Name+"|"+p.Latest) {
			continue
		}
		name := p.Name
		if p.Agent {
			name = "Portainer's agent on " + p.Name
		}
		l = append(l, news{name, name + ": " + to(p.Version, p.Latest), "Version " + p.Latest + " is out. It runs " + p.Version + " now. " + firstNonEmpty(p.Note, "Upgrade it on its server.")})
	}
	for _, u := range apps {
		if isPortainer(u.Image) || u.failed() { // told above, by its own version; or told when it failed
			continue
		}
		if !u.Ready() || u.Problem != "" || u.Mode == UpdateOff || !u.wantedNow() || u.State != "" && u.State != "running" || !fresh("updateready|"+u.Slot+"|"+u.Digest) {
			continue
		}
		if u.Many() {
			what, next := "There are updates for "+andList(u.ReadyApps())+".", " Nothing changes until you press Update."
			if by := firstNonEmpty(u.ByHand, u.Blocked); by != "" {
				next = " " + by
			} else if u.Mode == UpdateAuto {
				next = " The whole stack updates by itself when it isn't busy."
			}
			l = append(l, news{"The stack " + u.Name, "Stack " + u.Name + ": " + andList(u.ReadyApps()), what + next})
			continue
		}
		what := "A newer version is ready."
		if v := firstNonEmpty(u.Offered, u.Latest); v != "" && v != u.Version {
			what = "Version " + v + " is ready."
			if u.Version != "" {
				what += " It runs " + u.Version + " now."
			}
		}
		next := " Nothing changes until you press Update."
		if by := firstNonEmpty(u.ByHand, u.Blocked); by != "" {
			next = " " + by
		} else if u.Mode == UpdateAuto {
			next = " It updates by itself when it isn't busy."
		}
		l = append(l, news{u.Name, u.Name + ": " + to(u.Version, firstNonEmpty(u.Offered, u.Latest)), what + next})
	}
	if len(l) > 3 {
		var lines []string
		for i, n := range l {
			if i == 25 {
				lines = append(lines, "and "+strconv.Itoa(len(l)-i)+" more")
				break
			}
			lines = append(lines, n.line)
		}
		e.Notify(Notice{Event: "update_ready", Title: strconv.Itoa(len(l)) + " updates are ready", URL: "/updates", Description: strings.Join(lines, "\n"), At: time.Now()})
		return
	}
	for _, n := range l {
		e.Notify(Notice{Event: "update_ready", Title: n.name + " has an update", URL: "/updates", Description: n.text, At: time.Now()})
	}
}

// finishSwaps reports an update this app didn't see the end of, because it
// was restarted meanwhile: its own update, most of all.
func (e *Engine) finishSwaps(ctx context.Context, l map[string]AppUpdate) {
	if !e.updRun.TryLock() { // an update is under way: it reports for itself
		return
	}
	defer e.updRun.Unlock()
	for slot, u := range l {
		if u.Swap == "" || u.Problem != "" {
			continue
		}
		ok := u.Digest != u.Swap
		text := "Updated to " + firstNonEmpty(u.Version, "the newer build") + "."
		if !ok {
			text = "It still runs the old version. Look at it in Portainer."
		}
		e.editUpdate(ctx, slot, func(s *AppUpdate) {
			s.LastAt, s.LastText, s.LastBad = time.Now().Unix(), text, !ok
			if !ok {
				s.Failed = s.Swap
			}
			s.Swap = ""
		})
		n := Notice{Event: "update_done", Title: u.Name + " was updated", URL: "/updates", Description: text, At: time.Now()}
		if !ok {
			n.Event, n.Title = "update_failed", u.Name+" wasn't updated"
		}
		e.Notify(n)
	}
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// sharesNetwork: swapping such a container would cut another one off.
func sharesNetwork(c runningContainer, all []runningContainer) string {
	if id, ok := strings.CutPrefix(c.Network, "container:"); ok {
		for _, o := range all {
			if o.Env == c.Env && (o.ID == id || o.Name == id) && c.StackSlot != "" && o.StackSlot == c.StackSlot {
				return "" // the whole stack is redeployed together
			}
		}
		return "It uses another container's network (a VPN, perhaps), so update it by hand."
	}
	for _, o := range all {
		if o.StackSlot != "" && o.StackSlot == c.StackSlot {
			continue
		}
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
		var next *UpdateUnit
		for _, u := range e.UpdateUnits(ctx) {
			if !u.due() || e.updTried[u.Slot] {
				continue
			}
			if why := e.notYet(ctx, u); why != "" {
				if u.Waiting != why {
					e.editUpdate(ctx, u.Slot, func(s *AppUpdate) { s.Waiting = why })
				}
				continue
			}
			next = &u
			if !u.needs(careSelf) { // this app itself goes when nothing else is left
				break
			}
		}
		if next == nil || ctx.Err() != nil {
			e.updTried = nil
			return
		}
		if e.updTried == nil {
			e.updTried = map[string]bool{}
		}
		e.updTried[next.Slot] = true // once each per round
		if next.IsStack() {
			e.updateStack(ctx, *next)
		} else {
			e.updateApp(ctx, next.Slot)
		}
	}
}

func (e *Engine) updating(slot, what string) {
	e.updMu.Lock()
	e.updSlot, e.updDoing = slot, what
	e.updMu.Unlock()
}

// watching: is anyone playing something from Plex, or is it recording?
func (e *Engine) watching(ctx context.Context) (string, error) {
	if e.plex == nil {
		return "", errors.New("Plex isn't connected")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	l, err := e.plex.Sessions(ctx)
	if err == nil && len(l) > 0 {
		return "for " + plural(len(l), "stream") + " to end", nil
	}
	if err != nil {
		return "", err
	}
	n, err := e.plex.Recordings(ctx)
	if n > 0 {
		return "for " + plural(n, "recording") + " to end", nil
	}
	return "", err
}

// stillRuns is called when a swap failed. Portainer puts the old container
// back when a new one won't start, but not when stopping the old one is what
// went wrong: then it is started again here. It says how the app is now.
func (e *Engine) stillRuns(ctx context.Context, p *portainer, was runningContainer, name string) string {
	up := 0
	for try := 0; try < 10; try++ {
		if try > 0 && sleepCtx(ctx, appUpdatePoll) != nil {
			break
		}
		all, _, err := p.containers(ctx)
		if err != nil {
			continue
		}
		var c *runningContainer
		for i := range all {
			if all[i].Env == was.Env && (all[i].ID == was.ID || all[i].Name == was.Name && all[i].running()) {
				c = &all[i]
				break
			}
		}
		switch {
		case c == nil:
		case c.running():
			if up++; up == 5 { // a stop that was asked for can take a moment
				return name + " still runs the old version."
			}
		case c.ID == was.ID && c.Name == was.Name:
			up = 0
			if err := p.start(ctx, *c); err != nil {
				e.log.Warn("app not started again", "app", name, "err", err)
			}
		}
	}
	return name + " may be stopped. Open Portainer and start it."
}

func (e *Engine) updateApp(ctx context.Context, slot string) {
	var a updApp
	var st AppUpdate
	for _, u := range e.AppUpdates(ctx) {
		if u.Slot == slot {
			st, a = u, updApp{slot: slot, kind: containerKind, name: u.Name}
		}
	}
	for _, x := range updApps() {
		if x.slot == slot {
			a = x
		}
	}
	if a.slot == "" {
		return
	}
	e.updating(slot, "Checking that it isn't busy")
	wait := func(why string) { e.editUpdate(ctx, slot, func(u *AppUpdate) { u.Waiting = why }) }
	busy := func() bool {
		why, err := "", error(nil)
		switch {
		case a.kind != containerKind:
			why, err = a.busy(ctx)
		case st.care() == carePlex:
			why, err = e.watching(ctx)
		case st.care() == careSelf && e.Jobs != nil && e.Jobs.BlocksRestart():
			why = "for a running job to finish"
		}
		if err != nil {
			why = "for it to answer"
		}
		if why != "" {
			wait(why)
		}
		return why != ""
	}
	if busy() {
		return
	}
	wait("")
	bg := context.WithoutCancel(ctx)
	fail := func(what string) {
		e.log.Warn("app update failed", "app", a.name, "why", what)
		e.editUpdate(bg, slot, func(u *AppUpdate) {
			u.Failed, u.Approved, u.Swap, u.LastAt, u.LastText, u.LastBad = st.Digest, "", "", time.Now().Unix(), what, true
			u.Hold, u.Anyway = "", ""
		})
		e.Notify(Notice{Event: "update_failed", Title: a.name + " wasn't updated", URL: "/updates", Description: what, At: time.Now()})
	}
	p, err := e.portainer(ctx)
	if err != nil {
		wait("for Portainer")
		return
	}
	// find is the app's container as it is now.
	find := func(ctx context.Context) (*runningContainer, []runningContainer, error) {
		all, down, err := p.containers(ctx)
		if err != nil {
			return nil, nil, err
		}
		for i := range all {
			if all[i].Ref() == st.Container {
				return &all[i], all, nil
			}
		}
		if len(down) > 0 {
			return nil, nil, errors.New("a server isn't answering")
		}
		return nil, all, nil
	}
	c, all, err := find(ctx)
	if err != nil {
		e.log.Warn("app update waits: Portainer didn't answer", "app", a.name, "err", err)
		wait("for Portainer to answer")
		return
	}
	if c == nil || !c.running() {
		fail("Its container isn't running any more. Nothing was changed.")
		return
	}
	// It may have been updated by hand since the last look.
	e.updating(slot, "Looking up the newest image")
	l, err := p.look(ctx, *c, p.newest)
	if err != nil {
		wait("for its newest image to be found")
		return
	}
	if l.Newer != st.Digest {
		e.editUpdate(ctx, slot, func(u *AppUpdate) {
			u.Digest, u.Approved, u.Latest, u.LBuilt, u.Checked = l.Newer, "", "", 0, time.Now().Unix()
			if l.Newer == "" {
				u.Version, u.Latest = firstNonEmpty(l.Version, u.Version), l.Version
			} else if st.Approved != "" && st.Mode != UpdateAuto {
				u.askAgain()
			}
		})
		return
	}
	named := *c
	named.Image = l.Ref
	if why := byHand(named, l, all); why != "" {
		fail(why + " Nothing was changed.")
		return
	}
	// Get the new image and see that it is there, while the app still runs.
	e.updating(slot, "Downloading the new image")
	later, bad := p.fetch(ctx, c.Env, l)
	switch {
	case ctx.Err() != nil: // stopping: it goes on after the restart
		return
	case later != "":
		wait(later)
		return
	case bad != "":
		fail(bad + " Nothing was changed.")
		return
	}
	db := &dbGuard{e: e, p: p}
	if err := db.add(ctx, *c, l); err != nil {
		wait("for Portainer to answer")
		return
	}
	// hold leaves a database alone, and asks: a yes after this goes ahead anyway.
	hold := func(why, accept string) bool {
		if why == "" || strings.Contains(st.Anyway, accept) {
			return false
		}
		_ = db.tagBack(bg, db.dbs)
		fail(why + " Nothing was changed. Press Update to go ahead anyway.")
		e.editUpdate(bg, slot, func(u *AppUpdate) { u.Hold = strings.TrimSpace(st.Anyway + " " + accept) })
		return true
	}
	if why, never := db.majors(ctx); never {
		_ = db.tagBack(bg, db.dbs)
		fail(why)
		return
	} else if hold(why, "It can't go back to the old version afterwards.") {
		return
	}
	if len(db.dbs) > 0 && db.dbs[0].loose && hold("Its data isn't in a volume with a name, so the new container could start empty.", "It could start empty.") {
		return
	}
	if busy() { // the download can take a while
		return
	}
	if a.kind == containerKind {
		st.Version = l.Version
	} else if v, err := a.version(ctx); err == nil {
		st.Version = v
	}
	if (AppUpdate{Kind: a.kind}).Backup() {
		e.updating(slot, "Backing up "+a.name+" first")
		if err := a.backup(ctx); err != nil {
			if ctx.Err() == nil {
				fail(a.name + " couldn't be backed up first (" + err.Error() + "). Nothing was changed.")
			}
			return
		}
	}
	if why := db.save(ctx, func(what string) { e.updating(slot, what) }); ctx.Err() != nil {
		return
	} else if hold(why, "It isn't backed up first.") {
		return
	}
	e.updating(slot, "Restarting "+a.name+" with the new image")
	e.log.Info("updating app", "app", a.name, "container", c.Name, "server", c.EnvName)
	// Kept first: updating BackTrackarr itself ends this very program.
	e.editUpdate(ctx, slot, func(u *AppUpdate) { u.Swap, u.Approved, u.Anyway = st.Digest, "", "" })
	// A shutdown of this app mustn't cut Portainer off halfway.
	var lost *url.Error
	if err := p.recreate(bg, *c); err != nil && !errors.As(err, &lost) {
		e.updating(slot, "Making sure "+a.name+" still runs")
		what := upperFirst(strings.TrimSuffix(err.Error(), "."))
		if strings.Contains(err.Error(), "error during connect") { // names a long address
			what = "Portainer lost its connection to " + c.EnvName + " halfway"
		}
		_ = db.tagBack(bg, db.dbs)
		fail(what + ". " + e.stillRuns(bg, p, *c, a.name))
		return
	} else if err != nil {
		// Portainer finishes a swap even when nobody is listening, so what
		// counts is what runs afterwards.
		e.log.Info("lost Portainer during an update, watching for the result", "app", a.name)
	}
	e.updating(slot, "Waiting for "+a.name+" to come back")
	now, up, good := "", false, 0
	for end := time.Now().Add(appReturnWait); time.Now().Before(end) && good < 2; {
		if sleepCtx(ctx, appUpdatePoll) != nil {
			return // Swap is still set, so the next check reports it
		}
		if c, _, err = find(bg); err != nil || c == nil {
			good = 0
			continue
		}
		up = c.running()
		if a.kind != containerKind {
			if now, err = a.version(bg); err == nil {
				good = 2
			}
		} else if up && !strings.Contains(c.Status, "health: starting") && !strings.Contains(c.Status, "unhealthy") && len(db.down(bg, []runningContainer{*c})) == 0 {
			good++ // twice in a row: not one that keeps falling over
		} else {
			good = 0
		}
	}
	note := ""
	if good < 2 && len(db.dbs) > 0 {
		list := func(ctx context.Context) ([]runningContainer, error) {
			now, all, err := find(ctx)
			if err == nil && now != nil {
				c = now
			}
			return all, err
		}
		if _, err := list(bg); err != nil {
			fail("The database was updated, but Portainer hasn't answered since. Open it there and see that it runs.")
			return
		}
		e.updating(slot, "Putting the old version back")
		fail(db.putBack(bg, db.dbs, func() error { return p.recreate(bg, *c) }, list))
		return
	}
	if good < 2 {
		if a.kind != containerKind || !up {
			fail(a.name + "'s container was updated, but " + a.name + " hasn't answered since. Open Portainer and read its log.")
			return
		}
		note = " Docker says it isn't healthy yet, so have a look at it."
	}
	after := imageLook{}
	if c != nil {
		after, err = p.look(bg, *c, p.newest)
	}
	if err == nil && after.Newer == st.Digest {
		fail("It still runs the old version. Look at it in Portainer.")
		return
	}
	if a.kind == containerKind {
		now = after.Version
	}
	text := "Its container was updated to the newer build."
	if now != "" && st.Version != "" && now != st.Version {
		text = "Updated from " + st.Version + " to " + now + "."
	} else if now != "" {
		text = "Its container was renewed. " + a.name + " itself is still " + now + "."
		if st.Version == "" {
			text = "Updated to " + now + "."
		}
	}
	if db.saved() {
		text += " It was backed up first."
	}
	text += note
	e.editUpdate(bg, slot, func(u *AppUpdate) {
		u.Digest, u.Approved, u.Failed, u.Offered, u.Swap, u.Version, u.Latest, u.Hold = "", "", "", "", "", now, now, ""
		u.Built, u.LBuilt = after.Built, after.Built
		if c != nil {
			u.Link = p.base + "/#!/" + strconv.Itoa(c.Env) + "/docker/containers/" + c.ID
		}
		u.LastAt, u.LastText, u.LastBad = time.Now().Unix(), text, note != ""
	})
	e.Notify(Notice{Event: "update_done", Title: a.name + " was updated", URL: "/updates", Description: text, At: time.Now()})
}

// RunAppUpdates checks every six hours, and every five minutes tries the
// updates that were waiting for an app to be free.
func (e *Engine) RunAppUpdates(ctx context.Context) {
	var last time.Time
	for {
		if e.PortainerSet() {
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
