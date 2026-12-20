package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Preferred release groups. Sonarr and Radarr decide what is an upgrade:
// BackTrackarr gives each preferred group a Custom Format with a score in
// every quality profile (the first group highest), starts a search when a
// new download arrives from any other group, holds that search while the
// title is playing, and unmonitors a title once the first group's copy is
// in, so nothing replaces it. Nothing is marked unwatched.

// UpgradeSettings is the Upgrades panel on Settings.
type UpgradeSettings struct {
	On     bool     `json:"on"`     // search new downloads for a preferred group's copy
	Groups []string `json:"groups"` // best first
}

const (
	upgradeSettingsKV = "upgrade|settings"
	upgradePendingKV  = "upgrade|pending"
	upgradeFormatName = "BackTrackarr: "
	upgradeKeepTrying = 48 * time.Hour
)

// DefaultUpgradeGroups is the order asked for: PSA, then NeoNoir, then Ivy.
var DefaultUpgradeGroups = []string{"PSA", "NeoNoir", "Ivy"}

func (e *Engine) UpgradeSettings(ctx context.Context) UpgradeSettings {
	s := UpgradeSettings{Groups: DefaultUpgradeGroups}
	if v, _ := e.st.GetKV(ctx, upgradeSettingsKV); v != "" {
		_ = json.Unmarshal([]byte(v), &s)
	}
	return s
}

func (e *Engine) SetUpgradeSettings(ctx context.Context, s UpgradeSettings) error {
	var groups []string
	seen := map[string]bool{}
	for _, g := range s.Groups {
		g = strings.TrimSpace(g)
		if g != "" && !seen[strings.ToLower(g)] {
			seen[strings.ToLower(g)] = true
			groups = append(groups, g)
		}
	}
	s.Groups = groups
	b, _ := json.Marshal(s)
	return e.st.SetKV(ctx, upgradeSettingsKV, string(b))
}

// groupRank is where a release group stands: 0 is the best, -1 not preferred.
func groupRank(groups []string, g string) int {
	for i, p := range groups {
		if strings.EqualFold(strings.TrimSpace(g), p) {
			return i
		}
	}
	return -1
}

// groupScore is a group's Custom Format score: 300, 200, 100 for three groups.
func groupScore(groups []string, i int) int { return (len(groups) - i) * 100 }

// upgradeInstances is every Sonarr and Radarr (not Whisparr).
func (e *Engine) upgradeInstances() []arrClient {
	var out []arrClient
	for _, in := range e.cfg.Arr {
		if in.Kind == "sonarr" || in.Kind == "radarr" {
			out = append(out, arrClient{in})
		}
	}
	return out
}

// PreferGroups writes the preferred groups into every Sonarr and Radarr: a
// Custom Format per group, scored in every quality profile, with upgrades
// allowed until the best group's copy is in. A group taken off the list
// keeps its format with a score of 0. It returns one line per instance.
func (e *Engine) PreferGroups(ctx context.Context) []string {
	groups := e.UpgradeSettings(ctx).Groups
	var out []string
	for _, a := range e.upgradeInstances() {
		n, err := a.preferGroups(ctx, groups)
		switch {
		case err != nil:
			out = append(out, a.inst.Name+": not changed: "+err.Error())
		default:
			out = append(out, fmt.Sprintf("%s: done, %d quality profiles", a.inst.Name, n))
		}
	}
	if len(out) == 0 {
		out = append(out, "No Sonarr or Radarr is connected.")
	}
	return out
}

func (a arrClient) preferGroups(ctx context.Context, groups []string) (int, error) {
	var formats []map[string]any
	if err := a.do(ctx, http.MethodGet, "/customformat", nil, nil, &formats); err != nil {
		return 0, err
	}
	ids := map[string]int{} // our format name -> id
	for _, f := range formats {
		if name, _ := f["name"].(string); strings.HasPrefix(name, upgradeFormatName) {
			ids[name] = jsonInt(f["id"])
		}
	}
	scores := map[int]int{} // format id -> score; 0 for groups no longer listed
	for name, id := range ids {
		if groupRank(groups, strings.TrimPrefix(name, upgradeFormatName)) < 0 {
			scores[id] = 0
		}
	}
	for i, g := range groups {
		name := upgradeFormatName + g
		f := map[string]any{"name": name, "includeCustomFormatWhenRenaming": false, "specifications": []map[string]any{{
			"name": "Release group " + g, "implementation": "ReleaseGroupSpecification", "negate": false, "required": true,
			"fields": []map[string]any{{"name": "value", "value": "^" + regexp.QuoteMeta(g) + "$"}},
		}}}
		var saved map[string]any
		if id, ok := ids[name]; ok {
			f["id"] = id
			if err := a.do(ctx, http.MethodPut, "/customformat/"+strconv.Itoa(id), nil, f, &saved); err != nil {
				return 0, err
			}
		} else if err := a.do(ctx, http.MethodPost, "/customformat", nil, f, &saved); err != nil {
			return 0, err
		}
		scores[jsonInt(saved["id"])] = groupScore(groups, i)
	}
	var profiles []map[string]any
	if err := a.do(ctx, http.MethodGet, "/qualityprofile", nil, nil, &profiles); err != nil {
		return 0, err
	}
	top := 0
	if len(groups) > 0 {
		top = groupScore(groups, 0)
	}
	for _, p := range profiles {
		items, _ := p["formatItems"].([]any)
		have := map[int]bool{}
		for _, it := range items {
			if m, ok := it.(map[string]any); ok {
				id := jsonInt(m["format"])
				if s, ours := scores[id]; ours {
					m["score"] = s
					have[id] = true
				}
			}
		}
		var add []int
		for id := range scores {
			if !have[id] {
				add = append(add, id)
			}
		}
		sort.Ints(add)
		for _, id := range add {
			items = append(items, map[string]any{"format": id, "score": scores[id]})
		}
		p["formatItems"] = items
		if top > 0 {
			p["upgradeAllowed"] = true
			if jsonInt(p["cutoffFormatScore"]) < top {
				p["cutoffFormatScore"] = top
			}
			if jsonInt(p["minUpgradeFormatScore"]) < 1 {
				p["minUpgradeFormatScore"] = 1
			}
		}
		if err := a.do(ctx, http.MethodPut, "/qualityprofile/"+strconv.Itoa(jsonInt(p["id"])), nil, p, nil); err != nil {
			return 0, err
		}
	}
	return len(profiles), nil
}

func jsonInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

// ---- searching ----

// CanSearch says whether a Sonarr ("show") or Radarr ("movie") is connected.
func (e *Engine) CanSearch(kind string) bool {
	want := map[string]string{"show": "sonarr", "movie": "radarr"}[kind]
	for _, a := range e.upgradeInstances() {
		if a.inst.Kind == want {
			return true
		}
	}
	return false
}

// SearchTarget is what a search button is for. Season 0 with Episode 0 is
// the whole show; a Season with no Episode is that season.
type SearchTarget struct {
	Kind            string // "show" or "movie"
	Title           string
	Year            int
	Season, Episode int
}

// SearchReleases asks each Sonarr or Radarr that has the title to search for
// it now, and says what it did.
func (e *Engine) SearchReleases(ctx context.Context, t SearchTarget) (string, error) {
	want := "radarr"
	if t.Kind == "show" {
		want = "sonarr"
	}
	var done []string
	for _, a := range e.upgradeInstances() {
		if a.inst.Kind != want {
			continue
		}
		ok, err := a.search(ctx, t)
		if err != nil {
			return "", err
		}
		if ok {
			done = append(done, a.inst.Name)
		}
	}
	if len(done) == 0 {
		return "", fmt.Errorf("%s isn't in any %s", t.Title, map[string]string{"sonarr": "Sonarr", "radarr": "Radarr"}[want])
	}
	return strings.Join(done, " and "), nil
}

func (a arrClient) search(ctx context.Context, t SearchTarget) (bool, error) {
	if a.inst.Kind == "radarr" {
		id, err := a.findTitle(ctx, "/movie", t.Title, t.Year)
		if id == 0 || err != nil {
			return false, err
		}
		return true, a.command(ctx, map[string]any{"name": "MoviesSearch", "movieIds": []int{id}})
	}
	id, err := a.findTitle(ctx, "/series", t.Title, t.Year)
	if id == 0 || err != nil {
		return false, err
	}
	switch {
	case t.Episode > 0:
		eps, err := a.episodeIDs(ctx, id, t.Season, t.Episode)
		if err != nil || len(eps) == 0 {
			return false, err
		}
		return true, a.command(ctx, map[string]any{"name": "EpisodeSearch", "episodeIds": eps})
	case t.Season > 0:
		return true, a.command(ctx, map[string]any{"name": "SeasonSearch", "seriesId": id, "seasonNumber": t.Season})
	}
	return true, a.command(ctx, map[string]any{"name": "SeriesSearch", "seriesId": id})
}

// SearchAll asks every Sonarr and Radarr to search for everything missing and
// everything below its quality profile's cutoff, which includes titles whose
// copy isn't from the first preferred group yet. One line per instance.
func (e *Engine) SearchAll(ctx context.Context) []string {
	var out []string
	for _, a := range e.upgradeInstances() {
		missing, cutoff := "MissingEpisodeSearch", "CutoffUnmetEpisodeSearch"
		if a.inst.Kind == "radarr" {
			missing, cutoff = "MissingMoviesSearch", "CutoffUnmetMoviesSearch"
		}
		err := a.command(ctx, map[string]any{"name": missing})
		if err == nil {
			err = a.command(ctx, map[string]any{"name": cutoff})
		}
		if err != nil {
			out = append(out, a.inst.Name+": not started: "+err.Error())
		} else {
			out = append(out, a.inst.Name+": searching")
		}
	}
	if len(out) == 0 {
		out = append(out, "No Sonarr or Radarr is connected")
	}
	return out
}

func (a arrClient) command(ctx context.Context, body map[string]any) error {
	return a.do(ctx, http.MethodPost, "/command", nil, body, nil)
}

// findTitle finds a show or movie by its title, and its year when there is one.
func (a arrClient) findTitle(ctx context.Context, path, title string, year int) (int, error) {
	var all []struct {
		ID    int    `json:"id"`
		Title string `json:"title"`
		Year  int    `json:"year"`
	}
	if err := a.do(ctx, http.MethodGet, path, nil, nil, &all); err != nil {
		return 0, err
	}
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	found := 0
	for _, it := range all {
		if norm(it.Title) != norm(title) {
			continue
		}
		if year > 0 && it.Year == year {
			return it.ID, nil
		}
		if found == 0 {
			found = it.ID
		}
	}
	return found, nil
}

func (a arrClient) episodeIDs(ctx context.Context, seriesID, season, episode int) ([]int, error) {
	var eps []struct {
		ID      int `json:"id"`
		Season  int `json:"seasonNumber"`
		Episode int `json:"episodeNumber"`
	}
	if err := a.do(ctx, http.MethodGet, "/episode", url.Values{"seriesId": {strconv.Itoa(seriesID)}}, nil, &eps); err != nil {
		return nil, err
	}
	var out []int
	for _, ep := range eps {
		if ep.Season == season && (episode == 0 || ep.Episode == episode) {
			out = append(out, ep.ID)
		}
	}
	return out, nil
}

// ---- after an import ----

// upgradeImport is what an import event tells: who, what, and from which group.
type upgradeImport struct {
	Instance   string `json:"instance"`
	Kind       string `json:"kind"` // sonarr | radarr
	Title      string `json:"title"`
	Year       int    `json:"year,omitempty"`
	Season     int    `json:"season,omitempty"`
	Episodes   []int  `json:"episodes,omitempty"`    // episode numbers, for "is it playing"
	EpisodeIDs []int  `json:"episode_ids,omitempty"` // Sonarr's ids
	MovieID    int    `json:"movie_id,omitempty"`
	Group      string `json:"group"`
	Since      int64  `json:"since"`
}

// upgradeAfterImport runs on each Sonarr or Radarr import. The best group's
// copy unmonitors the title; any other new download (not an upgrade) gets a
// search for a better group's copy, once nobody is watching it.
func (e *Engine) upgradeAfterImport(ctx context.Context, instance string, body []byte) {
	a, err := e.arr(instance)
	if err != nil || (a.inst.Kind != "sonarr" && a.inst.Kind != "radarr") {
		return
	}
	var p struct {
		EventType string `json:"eventType"`
		IsUpgrade bool   `json:"isUpgrade"`
		Series    *struct {
			Title string `json:"title"`
			Year  int    `json:"year"`
		} `json:"series"`
		Movie *struct {
			ID    int    `json:"id"`
			Title string `json:"title"`
			Year  int    `json:"year"`
		} `json:"movie"`
		Episodes []struct {
			ID      int `json:"id"`
			Season  int `json:"seasonNumber"`
			Episode int `json:"episodeNumber"`
		} `json:"episodes"`
		EpisodeFile *struct {
			ReleaseGroup string `json:"releaseGroup"`
		} `json:"episodeFile"`
		MovieFile *struct {
			ReleaseGroup string `json:"releaseGroup"`
		} `json:"movieFile"`
		Release *struct {
			ReleaseGroup string `json:"releaseGroup"`
		} `json:"release"`
	}
	if json.Unmarshal(body, &p) != nil || (p.EventType != "Download" && p.EventType != "ImportComplete") {
		return
	}
	set := e.UpgradeSettings(ctx)
	if len(set.Groups) == 0 {
		return
	}
	im := upgradeImport{Instance: instance, Kind: a.inst.Kind, Since: time.Now().Unix()}
	switch {
	case p.EpisodeFile != nil:
		im.Group = p.EpisodeFile.ReleaseGroup
	case p.MovieFile != nil:
		im.Group = p.MovieFile.ReleaseGroup
	}
	if im.Group == "" && p.Release != nil {
		im.Group = p.Release.ReleaseGroup
	}
	if p.Series != nil {
		im.Title, im.Year = p.Series.Title, p.Series.Year
		for _, ep := range p.Episodes {
			im.Season = ep.Season
			im.Episodes = append(im.Episodes, ep.Episode)
			im.EpisodeIDs = append(im.EpisodeIDs, ep.ID)
		}
	} else if p.Movie != nil {
		im.Title, im.Year, im.MovieID = p.Movie.Title, p.Movie.Year, p.Movie.ID
	}
	if im.Title == "" {
		return
	}
	switch rank := groupRank(set.Groups, im.Group); {
	case rank == 0:
		if err := a.unmonitor(ctx, im); err != nil {
			e.log.Warn("upgrade: unmonitor failed", "instance", instance, "title", im.Title, "err", err)
			return
		}
		e.log.Info("upgrade: best group's copy is in; unmonitored", "instance", instance, "title", im.Title, "group", im.Group)
		e.dropPendingUpgrade(ctx, im)
	case !set.On || p.IsUpgrade:
		// Upgrades are Sonarr's and Radarr's own business; only new downloads are searched.
	default:
		e.addPendingUpgrade(ctx, im)
		go e.RunPendingUpgrades(context.WithoutCancel(ctx))
	}
}

func (a arrClient) unmonitor(ctx context.Context, im upgradeImport) error {
	if a.inst.Kind == "radarr" {
		if im.MovieID == 0 {
			return nil
		}
		return a.do(ctx, http.MethodPut, "/movie/editor", nil, map[string]any{"movieIds": []int{im.MovieID}, "monitored": false}, nil)
	}
	if len(im.EpisodeIDs) == 0 {
		return nil
	}
	return a.do(ctx, http.MethodPut, "/episode/monitor", nil, map[string]any{"episodeIds": im.EpisodeIDs, "monitored": false}, nil)
}

func (im upgradeImport) key() string {
	return im.Instance + "|" + strings.ToLower(im.Title) + "|" + strconv.Itoa(im.Season) + "|" + fmt.Sprint(im.Episodes)
}

func (e *Engine) pendingUpgrades(ctx context.Context) []upgradeImport {
	var out []upgradeImport
	if v, _ := e.st.GetKV(ctx, upgradePendingKV); v != "" {
		_ = json.Unmarshal([]byte(v), &out)
	}
	return out
}

func (e *Engine) savePendingUpgrades(ctx context.Context, l []upgradeImport) {
	b, _ := json.Marshal(l)
	_ = e.st.SetKV(ctx, upgradePendingKV, string(b))
}

func (e *Engine) addPendingUpgrade(ctx context.Context, im upgradeImport) {
	e.upgradeMu.Lock()
	defer e.upgradeMu.Unlock()
	l := e.pendingUpgrades(ctx)
	for _, old := range l {
		if old.key() == im.key() {
			return
		}
	}
	e.savePendingUpgrades(ctx, append(l, im))
}

func (e *Engine) dropPendingUpgrade(ctx context.Context, im upgradeImport) {
	e.upgradeMu.Lock()
	defer e.upgradeMu.Unlock()
	var keep []upgradeImport
	for _, old := range e.pendingUpgrades(ctx) {
		if old.key() != im.key() {
			keep = append(keep, old)
		}
	}
	e.savePendingUpgrades(ctx, keep)
}

// PendingUpgradeCount is how many searches wait for someone to stop watching.
func (e *Engine) PendingUpgradeCount(ctx context.Context) int { return len(e.pendingUpgrades(ctx)) }

// RunPendingUpgrades starts each waiting search whose title nobody is
// playing. A search still waiting after two days is dropped.
func (e *Engine) RunPendingUpgrades(ctx context.Context) {
	e.upgradeMu.Lock()
	defer e.upgradeMu.Unlock()
	playing, err := e.playingNow(ctx)
	if err != nil {
		return // can't tell: wait for the next round rather than risk it
	}
	var keep []upgradeImport
	for _, im := range e.pendingUpgrades(ctx) {
		if time.Since(time.Unix(im.Since, 0)) > upgradeKeepTrying {
			continue
		}
		if playing(im) {
			keep = append(keep, im)
			continue
		}
		a, err := e.arr(im.Instance)
		if err == nil {
			if im.Kind == "radarr" {
				err = a.command(ctx, map[string]any{"name": "MoviesSearch", "movieIds": []int{im.MovieID}})
			} else {
				err = a.command(ctx, map[string]any{"name": "EpisodeSearch", "episodeIds": im.EpisodeIDs})
			}
		}
		if err != nil {
			keep = append(keep, im)
			continue
		}
		e.log.Info("upgrade: searching for a preferred group's copy", "instance", im.Instance, "title", im.Title, "group", im.Group)
	}
	e.savePendingUpgrades(ctx, keep)
}

// RunUpgrades looks at the waiting searches every five minutes.
func (e *Engine) RunUpgrades(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.RunPendingUpgrades(ctx)
		}
	}
}

// playingNow says whether an import's title is playing in Plex right now.
func (e *Engine) playingNow(ctx context.Context) (func(upgradeImport) bool, error) {
	if e.plex == nil {
		return func(upgradeImport) bool { return false }, nil
	}
	live, err := e.plex.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	return func(im upgradeImport) bool {
		for _, s := range live {
			if im.Kind == "radarr" && s.Type == "movie" && norm(s.Title) == norm(im.Title) {
				return true
			}
			if im.Kind == "sonarr" && s.Type == "episode" && norm(s.GrandparentTitle) == norm(im.Title) && s.ParentIndex == im.Season {
				for _, ep := range im.Episodes {
					if ep == s.Index {
						return true
					}
				}
			}
		}
		return false
	}, nil
}
