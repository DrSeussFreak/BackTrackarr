package core

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// Who shows up in the app's lists of people. Years of history collect names
// that no longer have access: they are left out of the pickers, and nothing of
// theirs is deleted. By default a person is shown when Plex shares the server
// with them now, when they have watched something lately, or when they are
// the main user. Each person can also be pinned to always or never show.

const (
	peopleKey         = "people|settings"
	peoplePlexKey     = "people|plex" // the last list Plex gave, for when it can't be reached
	defaultRecentDays = 90
	plexAccessEvery   = 30 * time.Minute
)

// PeopleSettings is how the lists of people are narrowed.
type PeopleSettings struct {
	ShowEveryone bool     `json:"show_everyone"` // no narrowing, apart from Hide
	RecentDays   int      `json:"recent_days"`   // someone who watched within this many days is shown; 0 turns that off
	Show         []string `json:"show"`          // always shown
	Hide         []string `json:"hide"`          // never shown
	// Names maps a person's own name, in lower case, to the name shown for
	// them. It is display only: plays, rules and Plex keep the real name.
	Names map[string]string `json:"names,omitempty"`
}

// DisplayNames is the chosen name for each person who has one, keyed by
// their own name in lower case.
func (e *Engine) DisplayNames(ctx context.Context) map[string]string {
	return e.PeopleSettings(ctx).Names
}

func (e *Engine) PeopleSettings(ctx context.Context) PeopleSettings {
	p := PeopleSettings{RecentDays: defaultRecentDays}
	if v, _ := e.st.GetKV(ctx, peopleKey); v != "" {
		_ = json.Unmarshal([]byte(v), &p)
	}
	if p.RecentDays < 0 {
		p.RecentDays = 0
	}
	return p
}

func (e *Engine) SetPeopleSettings(ctx context.Context, p PeopleSettings) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return e.st.SetKV(ctx, peopleKey, string(b))
}

type plexAccess struct {
	Names []string `json:"names"`
	At    int64    `json:"at"`
}

// PlexAccess lists who can use the Plex server now: its owner and everyone it
// is shared with, managed users included. known is false when Plex has never
// answered, in which case nobody can be ruled out. With refresh it asks Plex
// again instead of using a recent answer.
func (e *Engine) PlexAccess(ctx context.Context, refresh bool) (names []string, at time.Time, known bool) {
	var last plexAccess
	if v, _ := e.st.GetKV(ctx, peoplePlexKey); v != "" {
		_ = json.Unmarshal([]byte(v), &last)
	}
	have := last.At > 0
	if e.plex == nil || (have && !refresh && time.Since(time.Unix(last.At, 0)) < plexAccessEvery) {
		return last.Names, time.Unix(last.At, 0), have
	}
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	machine, err := e.MachineID(cctx)
	if err != nil {
		return last.Names, time.Unix(last.At, 0), have
	}
	shared, err := e.plex.SharedUsers(cctx, machine)
	if err != nil {
		// Keep the last good answer: a plex.tv outage must not hide everyone.
		e.log.Warn("couldn't ask Plex who has access; using the last answer", "err", err)
		return last.Names, time.Unix(last.At, 0), have
	}
	var fresh []string
	acc, _ := e.plex.Accounts(cctx) // the server's own names for people, by account id
	if acc["1"] != "" {
		fresh = append(fresh, acc["1"]) // the owner
	}
	for _, s := range shared {
		if s.Username != "" {
			fresh = append(fresh, s.Username)
		}
		// Plays from Plex itself carry the name the server knows someone by
		// ("Gwen"), while plex.tv and Tautulli use the username
		// ("gwenfederman"). Both are the same person with access.
		if name := acc[s.UserID]; name != "" && !strings.EqualFold(name, s.Username) {
			fresh = append(fresh, name)
		}
	}
	now := time.Now()
	b, _ := json.Marshal(plexAccess{Names: fresh, At: now.Unix()})
	_ = e.st.SetKV(ctx, peoplePlexKey, string(b))
	return fresh, now, true
}

// Person is one name with history or Plex access, and whether it is shown.
type Person struct {
	Name     string
	Plays    int64
	LastPlay int64  // unix seconds, 0 if never
	Plex     bool   // can use the Plex server now
	Recent   bool   // watched within the recent window
	Main     bool   // the main user, always shown unless hidden by hand
	Display  string // the name chosen for them, if any
	Choice   string // auto | show | hide
	Visible  bool
	Why      string // one plain reason for Visible
}

func lowerSet(names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			out[n] = true
		}
	}
	return out
}

// People lists everyone with history here or access to Plex now, shown people
// first. PlexKnown is false when Plex has never said who has access.
func (e *Engine) People(ctx context.Context, refresh bool) (people []Person, plexAt time.Time, plexKnown bool, err error) {
	users, err := e.st.Users(ctx)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	set := e.PeopleSettings(ctx)
	access, plexAt, plexKnown := e.PlexAccess(ctx, refresh)
	onPlex, show, hide := lowerSet(access), lowerSet(set.Show), lowerSet(set.Hide)
	main := lowerSet(append([]string{e.defaultUser(ctx)}, e.cfg.ScrobbleUsers...))
	recentFrom := time.Now().Add(-time.Duration(set.RecentDays) * 24 * time.Hour).Unix()

	seen := map[string]bool{}
	add := func(name string, plays, last int64) {
		key := strings.ToLower(name)
		if name == "" || seen[key] {
			return
		}
		seen[key] = true
		p := Person{Name: name, Display: set.Names[key], Plays: plays, LastPlay: last, Plex: onPlex[key], Main: main[key], Choice: "auto",
			Recent: set.RecentDays > 0 && last >= recentFrom}
		switch {
		case hide[key]:
			p.Choice, p.Why = "hide", "you chose to hide them"
		case show[key]:
			p.Choice, p.Visible, p.Why = "show", true, "you chose to show them"
		case set.ShowEveryone:
			p.Visible, p.Why = true, "everyone is shown"
		case p.Plex:
			p.Visible, p.Why = true, "has Plex access now"
		case p.Main:
			p.Visible, p.Why = true, "the main user"
		case p.Recent:
			p.Visible, p.Why = true, "watched something lately"
		case !plexKnown:
			p.Visible, p.Why = true, "Plex hasn't said who has access yet"
		default:
			p.Why = "no Plex access now, and nothing watched lately"
		}
		people = append(people, p)
	}
	for _, u := range users {
		add(u.Name, u.Count, u.Last)
	}
	for _, n := range access {
		add(n, 0, 0)
	}
	sort.SliceStable(people, func(a, b int) bool {
		if people[a].Visible != people[b].Visible {
			return people[a].Visible
		}
		if people[a].Plays != people[b].Plays {
			return people[a].Plays > people[b].Plays
		}
		return strings.ToLower(people[a].Name) < strings.ToLower(people[b].Name)
	})
	return people, plexAt, plexKnown, nil
}

// VisibleUsers is the people with history who are shown, most plays first:
// what every "whose history?" picker offers.
func (e *Engine) VisibleUsers(ctx context.Context) ([]store.NameCount, error) {
	users, err := e.st.Users(ctx)
	if err != nil {
		return nil, err
	}
	people, _, _, err := e.People(ctx, false)
	if err != nil {
		return nil, err
	}
	ok := map[string]bool{}
	for _, p := range people {
		ok[strings.ToLower(p.Name)] = p.Visible
	}
	out := make([]store.NameCount, 0, len(users))
	for _, u := range users {
		if ok[strings.ToLower(u.Name)] {
			out = append(out, u)
		}
	}
	return out, nil
}

// PickablePeople is every shown name, by name, including people with Plex
// access who haven't watched anything yet: for rules about who must watch.
func (e *Engine) PickablePeople(ctx context.Context) []string {
	people, _, _, err := e.People(ctx, false)
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range people {
		if p.Visible {
			out = append(out, p.Name)
		}
	}
	sort.Slice(out, func(a, b int) bool { return strings.ToLower(out[a]) < strings.ToLower(out[b]) })
	return out
}
