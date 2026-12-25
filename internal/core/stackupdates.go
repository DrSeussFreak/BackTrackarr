package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Containers that belong to a stack in Portainer are updated as that stack,
// in one go: every image is downloaded, then Portainer redeploys the stack
// from its own file. A container Portainer has no stack for is updated alone.

const (
	stackKind = "stack"
	// redeployOnly is the yes to a stack that has nothing newer to get, but
	// has an app missing or stopped.
	redeployOnly = "redeploy"
)

// These are shorter in tests.
var stackDeployWait = 20 * time.Minute

// portainerStack is a stack kept in Portainer. Env holds passwords: it is
// only ever handed back to Portainer, never stored or logged.
type portainerStack struct {
	ID         int `json:"Id"`
	Name       string
	Type       int // 1 swarm, 2 compose, 3 Kubernetes
	Env        json.RawMessage
	EndpointID int `json:"EndpointId"`
	Status     int // 1 active, 2 stopped on purpose, 3 being deployed, 4 failed
	Option     *struct{ Prune bool }
	GitConfig  *struct {
		ReferenceName  string
		Authentication *struct {
			Username          string
			AuthorizationType int
		}
	}
	DeploymentStatus []struct {
		Status  int
		Message string
	}
}

func (s portainerStack) slot() string {
	return strconv.Itoa(s.EndpointID) + "/" + stackKind + ":" + strconv.Itoa(s.ID)
}

// stacks lists the compose stacks that are meant to run.
func (p *portainer) stacks(ctx context.Context) ([]portainerStack, error) {
	var l []portainerStack
	err := p.call(ctx, 20*time.Second, http.MethodGet, "/api/stacks", nil, &l)
	if errors.Is(err, errNotFound) {
		return nil, nil
	}
	return slices.DeleteFunc(l, func(s portainerStack) bool { return s.Type != 2 || s.Status == 2 }), err
}

func (p *portainer) stackFile(ctx context.Context, id int) (string, error) {
	var f struct{ StackFileContent string }
	err := p.call(ctx, 20*time.Second, http.MethodGet, "/api/stacks/"+strconv.Itoa(id)+"/file", nil, &f)
	if err == nil && strings.TrimSpace(f.StackFileContent) == "" {
		err = errors.New("Portainer didn't give the stack's file")
	}
	return f.StackFileContent, err
}

// stackServices reads which services a stack's file starts.
func stackServices(file string) ([]string, error) {
	var f struct {
		Services map[string]struct {
			Profiles any
			Scale    any
			Deploy   struct{ Replicas any }
		}
	}
	if err := yaml.Unmarshal([]byte(file), &f); err != nil {
		return nil, err
	}
	var out []string
	for name, s := range f.Services {
		if l, ok := s.Profiles.([]any); ok && len(l) > 0 || s.Scale == 0 || s.Deploy.Replicas == 0 {
			continue // not started with the rest
		}
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

// inStacks marks each container with the stack that owns it.
func inStacks(all []runningContainer, stacks []portainerStack) {
	for i, c := range all {
		for _, s := range stacks {
			if !c.Swarm && c.Stack != "" && c.Env == s.EndpointID && strings.EqualFold(c.Stack, s.Name) {
				all[i].StackSlot = s.slot()
			}
		}
	}
}

// redeploy has Portainer pull every image of a stack and start it again from
// its file, as "Re-pull image and redeploy" does there. The file and the
// variables go back exactly as they were read.
// Without pull it uses the images the server has.
func (p *portainer) redeploy(ctx context.Context, s portainerStack, pull bool) error {
	if s.Env == nil {
		return errors.New("Portainer didn't give the stack's variables, so it wasn't redeployed")
	}
	in := map[string]any{"Env": s.Env, "RepullImageAndRedeploy": pull, "PullImage": pull}
	if string(s.Env) == "null" {
		in["Env"] = []any{}
	}
	if s.Option != nil {
		in["Prune"] = s.Option.Prune
	}
	path := "/api/stacks/" + strconv.Itoa(s.ID)
	if g := s.GitConfig; g != nil {
		path += "/git/redeploy"
		in["RepositoryReferenceName"] = g.ReferenceName
		if a := g.Authentication; a != nil { // without a password, Portainer uses the one it has
			in["RepositoryAuthentication"], in["RepositoryUsername"], in["RepositoryAuthorizationType"] = true, a.Username, a.AuthorizationType
		}
	} else {
		file, err := p.stackFile(ctx, s.ID)
		if err != nil {
			return err
		}
		in["StackFileContent"] = file
	}
	if err := p.call(ctx, stackDeployWait, http.MethodPut, path+"?endpointId="+strconv.Itoa(s.EndpointID), in, nil); err != nil {
		return err
	}
	return p.deployed(ctx, s.ID)
}

// deployed waits until Portainer is done with a stack. Newer ones deploy after
// they have answered, and keep how it went with the stack.
func (p *portainer) deployed(ctx context.Context, id int) error {
	for end := time.Now().Add(stackDeployWait); ; {
		var s portainerStack
		err := p.call(ctx, 20*time.Second, http.MethodGet, "/api/stacks/"+strconv.Itoa(id), nil, &s)
		if err == nil && s.Status == 4 {
			why := "the stack couldn't be redeployed"
			if n := len(s.DeploymentStatus); n > 0 && s.DeploymentStatus[n-1].Message != "" {
				why = truncate(s.DeploymentStatus[n-1].Message, 300)
			}
			return errors.New("Portainer: " + why)
		}
		if err == nil && s.Status != 3 {
			return nil
		}
		if time.Now().After(end) {
			return errors.New("Portainer took too long to redeploy the stack")
		}
		if err := sleepCtx(ctx, appUpdatePoll); err != nil {
			return err
		}
	}
}

// UpdateUnit is what is updated in one go: a stack, or a container alone.
type UpdateUnit struct {
	AppUpdate
	Apps []AppUpdate // the stack's containers; empty for a container alone
}

// IsStack: it is updated by redeploying its stack.
func (u UpdateUnit) IsStack() bool { return u.Kind == stackKind }

// Many: a stack with more than one app.
func (u UpdateUnit) Many() bool { return len(u.Apps)+len(u.Missing) > 1 }

// CanRedeploy: nothing newer, but an app is missing or stopped.
func (u UpdateUnit) CanRedeploy() bool {
	return u.IsStack() && u.ByHand == "" && u.Blocked == "" && u.Mode != UpdateOff && !u.CanUpdate() && (len(u.Missing) > 0 || len(u.Stopped()) > 0)
}

// Stopped names the stack's apps that aren't running.
func (u UpdateUnit) Stopped() []string {
	var l []string
	for _, a := range u.Apps {
		if a.State != "" && a.State != "running" {
			l = append(l, a.Name)
		}
	}
	return l
}

// ReadyApps names the stack's apps that have a newer image.
func (u UpdateUnit) ReadyApps() []string {
	var l []string
	for _, a := range u.Apps {
		if a.Ready() {
			l = append(l, a.Name)
		}
	}
	return l
}

// AppNames names all of the stack's apps, the missing ones too.
func (u UpdateUnit) AppNames() []string {
	var l []string
	for _, a := range u.Apps {
		l = append(l, a.Name)
	}
	return append(l, u.Missing...)
}

// BacksUp: some app in it makes its own backup first.
func (u UpdateUnit) BacksUp() bool {
	return u.Backup() || slices.ContainsFunc(u.Apps, AppUpdate.Backup)
}

func (u UpdateUnit) wantedNow() bool {
	if !u.IsStack() {
		return u.wanted()
	}
	return slices.ContainsFunc(u.Apps, func(a AppUpdate) bool { return a.Ready() && a.wanted() })
}

// Wanted is for the page: is this more than the same version rebuilt?
func (u UpdateUnit) Wanted() bool { return u.wantedNow() }

// due: may it go ahead now?
func (u UpdateUnit) due() bool {
	if u.CanRedeploy() {
		return u.Approved == redeployOnly
	}
	return u.CanUpdate() && (u.Approved == u.Digest || u.Mode == UpdateAuto && u.wantedNow() && !u.failed() && len(u.Missing)+len(u.Stopped()) == 0)
}

// failed: this update, or a part of it, didn't work before. It isn't tried
// again by itself.
func (u UpdateUnit) failed() bool {
	return u.Ready() && (u.Failed == u.Digest || slices.ContainsFunc(u.Apps, func(a AppUpdate) bool { return a.Ready() && a.Failed == a.Digest }))
}

// DidFail is for the page.
func (u UpdateUnit) DidFail() bool { return u.failed() }

// andList is "a, b and c".
func andList(l []string) string {
	if len(l) < 2 {
		return strings.Join(l, "")
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

// stackDigest stands for all the newer images of a stack, "" for none.
func stackDigest(apps []AppUpdate) string {
	var l []string
	for _, a := range apps {
		if a.Ready() {
			l = append(l, a.Image+"@"+a.Digest)
		}
	}
	if len(l) == 0 {
		return ""
	}
	sort.Strings(l)
	sum := sha256.Sum256([]byte(strings.Join(slices.Compact(l), "\n")))
	return "stack:" + hex.EncodeToString(sum[:])
}

// UpdateUnits is everything on the App updates page: each stack once, then
// what runs outside of any.
func (e *Engine) UpdateUnits(ctx context.Context) []UpdateUnit {
	apps := e.AppUpdates(ctx)
	e.updMu.Lock()
	states, choices := e.updateStates(ctx), e.updateChoices(ctx)
	slot, doing := e.updSlot, e.updDoing
	e.updMu.Unlock()
	members := map[string][]AppUpdate{}
	var out []UpdateUnit
	for _, a := range apps {
		if _, ok := states[a.StackSlot]; ok && a.StackSlot != "" {
			members[a.StackSlot] = append(members[a.StackSlot], a)
		} else {
			out = append(out, UpdateUnit{AppUpdate: a})
		}
	}
	for k, s := range states {
		if s.Kind != stackKind || len(members[k]) == 0 && (s.Problem != "" || len(s.Missing) == 0) {
			continue
		}
		s.Slot = k
		ch, chosen := choices[k]
		u := stackUnit(s, members[k], ch, chosen)
		if k == slot {
			u.Doing = doing
		}
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name); a != b {
			return a < b
		}
		return out[i].Slot < out[j].Slot
	})
	return out
}

func stackUnit(s AppUpdate, apps []AppUpdate, choice AppUpdateChoice, chosen bool) UpdateUnit {
	sort.SliceStable(apps, func(i, j int) bool { return strings.ToLower(apps[i].Name) < strings.ToLower(apps[j].Name) })
	u := UpdateUnit{AppUpdate: s, Apps: apps}
	u.Digest, u.State, u.Stack = stackDigest(apps), "exited", s.Name
	var ask, auto, off int
	old := false
	for _, a := range apps {
		if a.State == "" || a.State == "running" {
			u.State = "running"
		}
		if u.Checked == 0 || a.Checked != 0 && a.Checked < u.Checked {
			u.Checked = a.Checked
		}
		if u.ByHand == "" {
			u.ByHand = a.ByHand
		}
		if u.Blocked == "" && a.Blocked != "" {
			u.Blocked = a.Blocked
			if len(apps) > 1 {
				u.Blocked = a.Name + ": " + a.Blocked
			}
		}
		old = old || a.Old
		if a.DB != "" && !a.Own { // it goes along with the app that uses it
			continue
		}
		switch a.Mode {
		case UpdateAuto:
			auto++
		case UpdateOff:
			off++
		default:
			ask++
		}
	}
	// Until a stack gets its own choice, it does what its apps were set to.
	switch {
	case chosen:
		u.choose(choice)
	case ask == 0 && off == 0:
		u.Mode = UpdateAuto
	case ask == 0 && auto == 0:
		u.Mode = UpdateOff
	default:
		u.Mode = UpdateAsk
	}
	if !chosen {
		u.Old = old
	}
	if u.ByHand != "" && u.Mode == UpdateAuto { // it can only tell
		u.Mode = UpdateAsk
	}
	if len(apps) == 1 && !u.Many() { // reads as the app itself
		a := apps[0]
		u.Name, u.Version, u.Latest, u.Offered, u.Built, u.LBuilt, u.Image = a.Name, a.Version, a.Latest, a.Offered, a.Built, a.LBuilt, a.Image
		u.Picks, u.Chosen = a.Picks, a.Chosen
		if u.Digest == "" {
			u.Problem = a.Problem
		}
		if u.LastAt < a.LastAt {
			u.LastAt, u.LastText, u.LastBad = a.LastAt, a.LastText, a.LastBad
		}
	}
	return u
}

// stackStates is what is kept about each stack itself, beside its apps.
func (e *Engine) stackStates(ctx context.Context, p *portainer, stacks []portainerStack, all []runningContainer, servers []portainerServer, next map[string]AppUpdate) {
	names := map[int]string{}
	for _, s := range servers {
		if s.Docker && !s.Down {
			names[s.ID] = s.Name
		}
	}
	for _, s := range stacks {
		server, ok := names[s.EndpointID]
		if !ok {
			continue
		}
		u := AppUpdate{Slot: s.slot(), Kind: stackKind, Name: s.Name, Server: server, Git: s.GitConfig != nil, Checked: time.Now().Unix(),
			Link: p.base + "/#!/" + strconv.Itoa(s.EndpointID) + "/docker/stacks/" + url.PathEscape(s.Name) + "?id=" + strconv.Itoa(s.ID) + "&type=2&regular=true"}
		var apps []AppUpdate
		for _, a := range next {
			if a.StackSlot == u.Slot {
				apps = append(apps, a)
			}
		}
		u.Digest = stackDigest(apps)
		if file, err := p.stackFile(ctx, s.ID); err != nil {
			e.log.Debug("stack file not read", "stack", s.Name, "err", err)
		} else if want, err := stackServices(file); err != nil {
			e.log.Debug("stack file not understood", "stack", s.Name)
		} else if s.Status != 3 {
			for _, w := range want {
				if !slices.ContainsFunc(all, func(c runningContainer) bool { return c.StackSlot == u.Slot && c.Service == w }) {
					u.Missing = append(u.Missing, w)
				}
			}
		}
		next[u.Slot] = u
	}
}

// updateStack updates a whole stack: all its images first, then one redeploy.
func (e *Engine) updateStack(ctx context.Context, u UpdateUnit) {
	slot, name := u.Slot, u.Name
	it := name
	if u.Many() {
		it = "the stack " + name
	}
	wait := func(why string) { e.editUpdate(ctx, slot, func(s *AppUpdate) { s.Waiting = why }) }
	bg := context.WithoutCancel(ctx)
	fail := func(what string) {
		e.log.Warn("stack update failed", "stack", name, "why", what)
		e.editUpdate(bg, slot, func(s *AppUpdate) {
			s.Failed, s.Approved, s.Swap, s.Waiting, s.LastAt, s.LastText, s.LastBad = u.Digest, "", "", "", time.Now().Unix(), what, true
			s.Hold, s.Anyway = "", ""
		})
		e.Notify(Notice{Event: "update_failed", Title: upperFirst(it) + " wasn't updated", URL: "/updates", Description: what, At: time.Now()})
	}

	// The connected *arr apps among them, which can say when they are free.
	arrs := map[string]updApp{}
	for _, a := range updApps() {
		if slices.ContainsFunc(u.Apps, func(m AppUpdate) bool { return m.Slot == a.slot }) {
			arrs[a.slot] = a
		}
	}
	busy := func() bool {
		for _, m := range u.Apps {
			why, err := "", error(nil)
			if a, ok := arrs[m.Slot]; ok {
				why, err = a.busy(ctx)
			} else if m.care() == carePlex {
				why, err = e.watching(ctx)
			} else if m.care() == careSelf && e.Jobs != nil && e.Jobs.BlocksRestart() {
				why = "for a running job to finish"
			}
			if err != nil {
				why = "for " + m.Name + " to answer"
			} else if why != "" && len(u.Apps) > 1 {
				why = "for " + m.Name + ", which has " + strings.TrimPrefix(strings.TrimPrefix(why, "to "), "for ")
			}
			if why != "" {
				wait(why)
				return true
			}
		}
		return false
	}
	e.updating(slot, "Checking that it isn't busy")
	if busy() {
		return
	}
	wait("")

	p, err := e.portainer(ctx)
	if err != nil {
		wait("for Portainer")
		return
	}
	id, _ := strconv.Atoi(slot[strings.LastIndexByte(slot, ':')+1:])
	stack := func(ctx context.Context) (*portainerStack, []runningContainer, []runningContainer, error) {
		l, err := p.stacks(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		all, down, err := p.containers(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		if slices.Contains(down, u.Server) {
			return nil, nil, nil, errors.New("its server isn't answering")
		}
		inStacks(all, l)
		var in []runningContainer
		for _, c := range all {
			if c.StackSlot == slot {
				in = append(in, c)
			}
		}
		for i := range l {
			if l[i].ID == id && l[i].slot() == slot {
				return &l[i], in, all, nil
			}
		}
		return nil, in, all, nil
	}
	s, before, all, err := stack(ctx)
	switch {
	case err != nil:
		e.log.Warn("stack update waits: Portainer didn't answer", "stack", name, "err", err)
		wait("for Portainer to answer")
		return
	case s == nil:
		fail("Portainer doesn't have this stack any more, or it was stopped there. Nothing was changed.")
		return
	case s.Status == 3:
		wait("for Portainer to finish redeploying it")
		return
	}

	// Look again: it may have been updated by hand, or have something newer still.
	e.updating(slot, "Looking up the newest images")
	type job struct {
		c runningContainer
		l imageLook
	}
	var jobs []job
	var now []AppUpdate
	for _, c := range before {
		l, err := p.look(ctx, c, p.newest)
		named := c
		named.Image = firstNonEmpty(l.Ref, c.Image)
		if why := byHand(named, l, all); why != "" {
			fail(c.Name + ": " + why + " Nothing was changed.")
			return
		}
		m := AppUpdate{Image: l.Ref}
		if err == nil {
			m.Digest = l.Newer
		} else if dbKind(named.Image, l.like) != "" && !errors.Is(err, errPinned) && len(l.have) > 0 ||
			slices.ContainsFunc(u.Apps, func(a AppUpdate) bool { return a.Container == c.Ref() && a.Ready() }) {
			// A redeploy downloads everything, so what a database would become must be known.
			wait("for the newest image of " + c.Name + " to be found")
			return
		}
		now = append(now, m)
		jobs = append(jobs, job{c, l})
	}
	if d := stackDigest(now); d != u.Digest && u.Approved != redeployOnly {
		for i, j := range jobs {
			for _, a := range u.Apps {
				if a.Container == j.c.Ref() && a.Digest != now[i].Digest {
					e.editUpdate(ctx, a.Slot, func(s *AppUpdate) {
						s.Digest, s.Latest, s.LBuilt, s.Checked = now[i].Digest, "", 0, time.Now().Unix()
						if s.Digest == "" {
							s.Version, s.Latest = firstNonEmpty(j.l.Version, s.Version), j.l.Version
						}
					})
				}
			}
		}
		e.editUpdate(ctx, slot, func(s *AppUpdate) {
			s.Digest, s.Approved = d, ""
			if d != "" && u.Approved != "" && u.Mode != UpdateAuto {
				s.askAgain()
			}
		})
		return
	}

	// Every image first, while everything still runs.
	done := map[string]bool{}
	for _, j := range jobs {
		if j.l.Newer == "" || done[j.l.Ref] {
			continue
		}
		done[j.l.Ref] = true
		e.updating(slot, "Downloading the new image for "+j.c.Name)
		later, bad := p.fetch(ctx, j.c.Env, j.l)
		if ctx.Err() != nil {
			return
		}
		if later != "" {
			wait(later)
			return
		}
		if bad != "" {
			if len(jobs) > 1 {
				bad = j.c.Name + ": " + bad
			}
			fail(bad + " Nothing was changed.")
			return
		}
	}
	db := &dbGuard{e: e, p: p}
	if len(done) > 0 { // with nothing newer, a redeploy leaves the databases as they are
		for _, j := range jobs {
			if err := db.add(ctx, j.c, j.l); err != nil {
				wait("for Portainer to answer")
				return
			}
		}
	}
	// hold leaves the stack alone, and asks: a yes after this goes ahead anyway.
	hold := func(why, accept string) bool {
		if why == "" || strings.Contains(u.Anyway, accept) {
			return false
		}
		_ = db.tagBack(bg, db.dbs)
		fail(why + " Nothing was changed. Press Update to go ahead anyway.")
		e.editUpdate(bg, slot, func(s *AppUpdate) { s.Hold = strings.TrimSpace(u.Anyway + " " + accept) })
		return true
	}
	if why, never := db.majors(ctx); never {
		_ = db.tagBack(bg, db.dbs)
		fail(why)
		return
	} else if hold(why, "The database can't go back to the old version afterwards.") {
		return
	}
	if busy() { // the downloads can take a while
		return
	}
	was := map[string]string{} // versions before, by app
	for _, m := range u.Apps {
		was[m.Slot] = m.Version
		if a, ok := arrs[m.Slot]; ok {
			if v, err := a.version(ctx); err == nil {
				was[m.Slot] = v
			}
			if m.Backup() {
				e.updating(slot, "Backing up "+m.Name+" first")
				if err := a.backup(ctx); err != nil {
					if ctx.Err() == nil {
						fail(m.Name + " couldn't be backed up first (" + err.Error() + "). Nothing was changed.")
					}
					return
				}
			}
		}
	}

	if why := db.save(ctx, func(what string) { e.updating(slot, what) }); ctx.Err() != nil {
		return
	} else if hold(why, "The database isn't backed up first.") {
		return
	}
	// The old database comes back by itself; a new version that failed isn't tried again.
	list := func(ctx context.Context) ([]runningContainer, error) { _, in, _, err := stack(ctx); return in, err }
	putBack := func(bad []*guardedDB) {
		e.updating(slot, "Putting the old database back")
		fail(db.putBack(bg, bad, func() error { return p.redeploy(bg, *s, false) }, list))
		for _, d := range bad {
			for _, m := range u.Apps {
				if m.Container == d.c.Ref() {
					e.editUpdate(bg, m.Slot, func(s *AppUpdate) { s.Failed = d.l.Newer })
				}
			}
		}
		_ = e.CheckAppUpdates(bg) // the other apps in it did change
	}

	e.updating(slot, "Redeploying "+it)
	e.log.Info("redeploying stack", "stack", s.Name, "server", u.Server)
	// Kept first: updating BackTrackarr itself ends this very program.
	e.editUpdate(ctx, slot, func(s *AppUpdate) { s.Swap, s.Approved, s.Anyway = u.Digest, "", "" })
	ran := map[string]bool{}
	for _, c := range before {
		if c.running() {
			ran[c.Service] = true
		}
	}
	for _, m := range u.Missing {
		ran[m] = true
	}
	err = whenFree(bg, func() error { return p.redeploy(bg, *s, true) })
	var lost *url.Error
	if errors.As(err, &lost) {
		// Portainer finishes even when nobody is listening.
		e.log.Info("lost Portainer during a redeploy, watching for the result", "stack", s.Name)
		err = p.deployed(bg, s.ID)
	}
	if err != nil {
		e.updating(slot, "Making sure "+it+" still runs")
		what := upperFirst(strings.TrimSuffix(err.Error(), ".")) + ". "
		if strings.Contains(what, "error during connect") {
			what = "Portainer lost its connection to " + u.Server + " halfway. "
		}
		if off := e.startAgain(bg, p, stack, ran); len(off) > 0 {
			what += andList(off) + " may be stopped. Open the stack in Portainer and look at it."
		} else {
			what += "Everything in it still runs."
		}
		// A new database that won't start is one reason for a redeploy to fail.
		if bad := db.settle(bg, list); len(bad) > 0 {
			putBack(bad)
			return
		}
		fail(what)
		return
	}

	e.updating(slot, "Waiting for "+it+" to come back")
	var after []runningContainer
	var off, sick []string
	var badDBs []*guardedDB
	for good, end := 0, time.Now().Add(appReturnWait); good < 2 && time.Now().Before(end); {
		if sleepCtx(ctx, appUpdatePoll) != nil {
			return // Swap is still set, so the next check reports it
		}
		if _, after, _, err = stack(bg); err != nil {
			good = 0
			continue
		}
		off, sick = notBack(ran, after)
		for _, a := range arrs {
			if _, err := a.version(bg); err != nil {
				sick = append(sick, a.name)
			}
		}
		badDBs = db.down(bg, after)
		if good++; len(off)+len(sick)+len(badDBs) > 0 {
			good = 0
		}
	}
	if len(badDBs) > 0 && err == nil {
		putBack(badDBs)
		return
	}
	if len(off) > 0 || err != nil {
		fail("The stack was redeployed, but " + firstNonEmpty(andList(off), "its server") + " hasn't come back since. Open the stack in Portainer and read its log.")
		return
	}

	// What runs now, app by app.
	var news, old []string
	for _, c := range after {
		l, lerr := p.look(bg, c, p.newest)
		var m AppUpdate
		for _, a := range u.Apps {
			if a.Container == c.Ref() {
				m = a
			}
		}
		if m.Slot == "" {
			continue // new to the page: the check below adds it
		}
		if lerr == nil && m.Digest != "" && l.Newer == m.Digest {
			old = append(old, m.Name)
			continue
		}
		v := l.Version
		if a, ok := arrs[m.Slot]; ok {
			v, _ = a.version(bg)
		}
		if m.Digest != "" {
			if v != "" && was[m.Slot] != "" && v != was[m.Slot] {
				news = append(news, m.Name+" from "+was[m.Slot]+" to "+v)
			} else {
				news = append(news, m.Name+" to its newest build")
			}
		}
		if lerr != nil {
			continue
		}
		e.editUpdate(bg, m.Slot, func(s *AppUpdate) {
			s.Digest, s.Offered, s.Version, s.Latest, s.State = l.Newer, "", firstNonEmpty(v, s.Version), firstNonEmpty(v, s.Version), c.State
			s.Built, s.LBuilt = l.Built, l.Built
			s.Link = p.base + "/#!/" + strconv.Itoa(c.Env) + "/docker/containers/" + c.ID
		})
	}
	sort.Strings(news)
	sort.Strings(old)
	if len(old) > 0 {
		fail(andList(old) + " still runs the old version. Look at the stack in Portainer.")
		return
	}
	text := "Redeployed. Everything in it runs."
	if len(news) > 0 {
		text = "Updated " + andList(news) + "."
		if !u.Many() {
			text = "Updated" + strings.TrimPrefix(news[0], name) + "."
		}
	}
	if db.saved() {
		text += " Its database was backed up first."
	}
	if len(sick) > 0 {
		text += " " + andList(sick) + " isn't healthy yet, so have a look at it."
	}
	e.editUpdate(bg, slot, func(s *AppUpdate) {
		s.Digest, s.Approved, s.Failed, s.Swap, s.Waiting, s.Hold, s.Missing = "", "", "", "", "", "", nil
		s.LastAt, s.LastText, s.LastBad = time.Now().Unix(), text, len(sick) > 0
	})
	e.Notify(Notice{Event: "update_done", Title: upperFirst(it) + " was updated", URL: "/updates", Description: text, At: time.Now()})
	if len(u.Missing) > 0 {
		_ = e.CheckAppUpdates(bg) // puts what came back on the page
	}
}

// notBack names what ran before and doesn't now, and what isn't healthy.
func notBack(ran map[string]bool, after []runningContainer) (off, sick []string) {
	for svc := range ran {
		up := false
		for _, c := range after {
			if c.Service != svc || !c.running() {
				continue
			}
			up = true
			if strings.Contains(c.Status, "health: starting") || strings.Contains(c.Status, "unhealthy") {
				sick = append(sick, c.Name)
			}
		}
		if !up {
			off = append(off, svc)
		}
	}
	sort.Strings(off)
	sort.Strings(sick)
	return off, sick
}

// startAgain is called when a redeploy failed halfway: what ran before and is
// stopped now is started. It names what still isn't running.
func (e *Engine) startAgain(ctx context.Context, p *portainer, stack func(context.Context) (*portainerStack, []runningContainer, []runningContainer, error), ran map[string]bool) []string {
	var off []string
	for range 5 {
		if sleepCtx(ctx, appUpdatePoll) != nil {
			break
		}
		_, in, _, err := stack(ctx)
		if err != nil {
			off = []string{"some of it"}
			continue
		}
		if off, _ = notBack(ran, in); len(off) == 0 {
			continue // a stop that was asked for can take a moment
		}
		for _, c := range in {
			if slices.Contains(off, c.Service) {
				if err := p.start(ctx, c); err != nil {
					e.log.Warn("app not started again", "app", c.Name, "err", err)
				}
			}
		}
	}
	return off
}

// fetch downloads the new image to a server and sees that it is there. later
// says what to wait for, bad why it can't be done.
func (p *portainer) fetch(ctx context.Context, env int, l imageLook) (later, bad string) {
	if err := p.pull(ctx, env, l.Ref); err != nil {
		if usedUp(err) || registryBusy(err) {
			return "for its image registry, which has had too many requests for now", ""
		}
		return "", "The new image couldn't be downloaded (" + strings.TrimSuffix(plainPortainerError(err), ".") + ")."
	}
	got, _, err := p.localImage(ctx, env, l.Ref)
	if err != nil {
		return "for Portainer to answer", ""
	}
	if !slices.Contains(got, l.Newer) && (len(got) == 0 || slices.ContainsFunc(got, func(d string) bool { return slices.Contains(l.have, d) })) {
		return "", "Portainer said it downloaded the new image, but the server still has the old one."
	}
	return "", ""
}
