package core

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// BackTrackarr's copy of the Plex library used to be up to an hour behind,
// while Frontarr asks Plex directly, so the two could disagree about a new
// file. Now it listens to Plex and copies what changed within seconds. The
// hourly refresh stays underneath: when the connection is away nothing is
// lost, it is only later.

var (
	liveWaitMin, liveWaitMax = time.Second, 5 * time.Minute // between tries to connect
	liveSettle               = time.Second                  // gathers a burst of changes
	liveRecount              = 10 * time.Minute             // a library is counted at most this often
	lookAgain                = 2 * time.Minute              // a title Plex doesn't have is asked for again after this
	lookBudget               = 4 * time.Second              // what a page waits for Plex to be asked
)

const liveMost = 500 // more changed titles than this at once are read as whole libraries

type plexLive struct {
	mu       sync.Mutex
	items    map[string]bool
	sections map[string]bool
	all      bool
	timer    *time.Timer
	work     sync.Mutex // one flush at a time
	counted  map[string]time.Time
	differed map[string][2]int // the counts that last set off a re-read
	looked   map[string]time.Time
	state    PlexLiveState // under mu, as is all but work
}

// PlexLiveState says whether Plex's live changes are being heard.
type PlexLiveState struct {
	On        bool   // this app listens at all: Plex is connected and the archive isn't off
	Connected bool   // the line is open now
	Since     int64  // when it opened or was lost
	Heard     int64  // when Plex last said something changed
	Problem   string // why it isn't open
}

// PlexLive is how the live connection is doing, for Health.
func (e *Engine) PlexLive() PlexLiveState {
	e.live.mu.Lock()
	defer e.live.mu.Unlock()
	return e.live.state
}

func (e *Engine) setPlexLive(connected bool, problem string) {
	e.live.mu.Lock()
	defer e.live.mu.Unlock()
	s := &e.live.state
	if !s.On || s.Connected != connected {
		s.Since = time.Now().Unix()
	}
	s.On, s.Connected, s.Problem = true, connected, problem
}

// RunPlexLive keeps listening, trying again with longer and longer waits. The
// log says when the connection comes or goes, not every try.
func (e *Engine) RunPlexLive(ctx context.Context) {
	wait, said, before := liveWaitMin, "", false
	e.setPlexLive(false, "")
	for ctx.Err() == nil {
		err := e.plex.Listen(ctx, func() {
			e.log.Info("listening to Plex's live changes")
			e.setPlexLive(true, "")
			e.wakeRatings() // what waited for Plex can go now
			wait, said = liveWaitMin, ""
			if before { // what happened meanwhile
				e.Jobs.Start(e.ctx, "archive ← plex", func(ctx context.Context, report func(string)) error { return e.ArchivePlex(ctx, false, report) })
			}
			before = true
		}, e.heardPlex)
		if ctx.Err() != nil {
			return
		}
		problem := "the connection ended"
		if err != nil {
			problem = err.Error()
		}
		e.setPlexLive(false, problem)
		if err != nil && err.Error() != said {
			said = err.Error()
			e.log.Warn("Plex's live changes: not connected; the regular refresh carries on", "err", said)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, liveWaitMax)
	}
}

func (e *Engine) heardPlex(c plex.Change) {
	if len(c.Items) == 0 && len(c.Sections) == 0 && !c.Scan {
		return
	}
	l := &e.live
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.items == nil {
		l.items, l.sections = map[string]bool{}, map[string]bool{}
	}
	for _, k := range c.Items {
		l.items[k] = true
	}
	for _, k := range c.Sections {
		l.sections[k] = true
	}
	l.all = l.all || c.Scan
	l.state.Heard = time.Now().Unix()
	clear(l.looked) // something may be there now that wasn't
	if l.timer == nil {
		l.timer = time.AfterFunc(liveSettle, e.flushPlex)
	}
}

func (e *Engine) flushPlex() {
	l := &e.live
	l.work.Lock()
	defer l.work.Unlock()
	l.mu.Lock()
	items, sections, all := l.items, l.sections, l.all
	l.items, l.sections, l.all, l.timer = nil, nil, false, nil
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(e.ctx, 5*time.Minute)
	defer cancel()
	many := len(items) > liveMost
	if !many {
		keys := make([]string, 0, len(items))
		for k := range items {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if err := e.copyFromPlex(ctx, keys); err != nil && ctx.Err() == nil {
			e.log.Warn("couldn't copy what changed in Plex; the regular refresh will", "err", err)
		}
	}
	if many {
		e.Jobs.Start(e.ctx, "archive ← plex", func(ctx context.Context, report func(string)) error { return e.ArchivePlex(ctx, false, report) })
	}
	if all || len(sections) > 0 {
		e.recount(ctx, sections, all)
	}
}

// copyFromPlex reads titles again, by their Plex keys, and keeps them. One
// Plex no longer has is marked gone, with everything under it.
func (e *Engine) copyFromPlex(ctx context.Context, keys []string) error {
	machine, err := e.MachineID(ctx)
	if err != nil {
		return err
	}
	parents := map[string]bool{}
	for part := range slices.Chunk(keys, 20) {
		raws, err := e.plex.MetadataRaw(ctx, part)
		if errors.Is(err, plex.ErrNotFound) { // none of them; make sure it is Plex saying so
			if now, err2 := e.plex.Identity(ctx); err2 != nil || now != machine {
				return err
			}
			raws, err = nil, nil
		}
		if err != nil {
			return err
		}
		got := map[string]bool{}
		for _, raw := range raws {
			it, err := plex.ParseLibItem(raw)
			if err != nil || it.RatingKey == "" {
				continue
			}
			got[it.RatingKey] = true
			if !slices.Contains([]string{"movie", "show", "season", "episode", "artist", "album", "track"}, it.Type) {
				continue
			}
			if _, err := e.st.SaveItem(ctx, toArchived(machine, plex.Section{}, it, raw)); err != nil {
				return err
			}
			for _, k := range []string{it.ParentRatingKey, it.GrandparentRatingKey} {
				if k != "" {
					parents[k] = true
				}
			}
		}
		for _, k := range part {
			if !got[k] {
				if err := e.st.MarkPlexTreeGone(ctx, machine, k); err != nil {
					return err
				}
			}
		}
	}
	var missing []string // a new show or season arrives with its first episode
	for k := range parents {
		if have, err := e.st.GetItemByKey(ctx, machine, k); err == nil && (have == nil || have.DeletedAt != 0) && !slices.Contains(keys, k) {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return e.copyFromPlex(ctx, missing)
	}
	return nil
}

// recount compares how many titles a scanned library holds with the copy, and
// reads the library again when they differ: a removed file Plex didn't name.
func (e *Engine) recount(ctx context.Context, sections map[string]bool, all bool) {
	machine, err := e.MachineID(ctx)
	if err != nil {
		return
	}
	secs, err := e.plex.Sections(ctx)
	if err != nil {
		return
	}
	var differ []string
	for _, s := range secs {
		e.live.mu.Lock()
		soon := time.Since(e.live.counted[s.Key]) < liveRecount
		if !soon && (all || sections[s.Key]) {
			if e.live.counted == nil {
				e.live.counted = map[string]time.Time{}
			}
			e.live.counted[s.Key] = time.Now()
		}
		e.live.mu.Unlock()
		if soon || !all && !sections[s.Key] {
			continue
		}
		types := plex.SectionTypes(s.Type)
		if len(types) == 0 {
			continue
		}
		theirs := 0
		for _, t := range types {
			n, err := e.plex.Count(ctx, s.Key, t)
			if err != nil {
				return
			}
			theirs += n
		}
		if ours, err := e.st.PlexItemCount(ctx, machine, s.Key); err == nil && ours != theirs {
			e.live.mu.Lock()
			if e.live.differed == nil {
				e.live.differed = map[string][2]int{}
			}
			if now := [2]int{ours, theirs}; e.live.differed[s.Key] != now { // reading it again didn't settle it last time
				e.live.differed[s.Key] = now
				differ = append(differ, s.Key)
			}
			e.live.mu.Unlock()
		}
	}
	if len(differ) > 0 {
		e.Jobs.Start(e.ctx, "archive ← plex", func(ctx context.Context, report func(string)) error { return e.RereadLibraries(ctx, differ, report) })
	}
}

// lookInPlex asks Plex for a film or show the copy doesn't have, before a
// page says it isn't there. For a show it also takes in the episodes that are
// missing. It reports whether anything was found and copied.
func (e *Engine) lookInPlex(ctx context.Context, typ, title string) bool {
	if e.plex == nil || title == "" {
		return false
	}
	l, id := &e.live, typ+"|"+strings.ToLower(title)
	l.mu.Lock()
	if time.Since(l.looked[id]) < lookAgain {
		l.mu.Unlock()
		return false
	}
	if l.looked == nil || len(l.looked) > 1000 {
		l.looked = map[string]time.Time{}
	}
	l.looked[id] = time.Now()
	l.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, lookBudget)
	defer cancel()
	machine, err := e.MachineID(ctx)
	if err != nil {
		return false
	}
	var keys []string
	if typ == "show" {
		if have, _ := e.st.PlexShows(ctx, title); len(have) > 0 {
			for _, h := range have {
				keys = append(keys, h.RatingKey)
			}
		}
	}
	var fetch []string
	if len(keys) == 0 {
		secs, err := e.plex.Sections(ctx)
		if err != nil {
			return false
		}
		n := map[string]int{"movie": 1, "show": 2}[typ]
		for _, s := range secs {
			if s.Type != typ {
				continue
			}
			raws, err := e.plex.Titled(ctx, s.Key, n, title)
			if err != nil {
				continue
			}
			for _, raw := range raws {
				if it, err := plex.ParseLibItem(raw); err == nil && it.Type == typ && strings.EqualFold(it.Title, title) {
					keys = append(keys, it.RatingKey)
				}
			}
		}
		fetch = append(fetch, keys...)
	}
	if typ == "show" {
		for _, k := range keys {
			leaves, err := e.plex.Leaves(ctx, k)
			if err != nil {
				continue
			}
			for _, it := range leaves {
				if have, err := e.st.GetItemByKey(ctx, machine, it.RatingKey); err == nil && (have == nil || have.DeletedAt != 0) {
					fetch = append(fetch, it.RatingKey)
				}
			}
		}
	}
	if len(fetch) == 0 {
		return false
	}
	if err := e.copyFromPlex(ctx, fetch); err != nil {
		e.log.Warn("couldn't look a title up in Plex", "err", err)
		return false
	}
	return true
}
