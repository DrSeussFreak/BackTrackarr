package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sonarr, Radarr and Whisparr can tell BackTrackarr the moment something is
// added, imported, renamed or deleted (their Settings, Connect, Webhook).
// Each event names one series or movie; that one title is read again from the
// instance, so the archive and the "already have it" filters are current
// within seconds. The scheduled scan stays as the backup for a missed event.

const (
	arrHookName   = "BackTrackarr"
	arrHookPath   = "/webhook/arr/"
	arrHookSeenKV = "arr_hook_at|" // + instance: when the last event arrived
)

// arrHookWait gathers a burst of events (a season import sends one per
// episode) into one read per title. A var so tests don't wait.
var arrHookWait = 3 * time.Second

type arrHooks struct {
	mu      sync.Mutex
	pending map[arrHookItem]bool // true: deleted in the instance
	timer   *time.Timer
}

type arrHookItem struct {
	instance, kind string // kind: series | movie
	id             int64
}

// ArrHookURL is the address an instance posts its events to.
func ArrHookURL(base, instance, token string) string {
	return base + arrHookPath + instance + "/" + token
}

// ArrEvent takes one webhook body from an instance. It answers at once and
// does the reading in the background.
func (e *Engine) ArrEvent(ctx context.Context, instance string, body []byte) (string, error) {
	if _, err := e.arr(instance); err != nil {
		return "", err
	}
	var ev struct {
		Type   string `json:"eventType"`
		Series *struct {
			ID int64 `json:"id"`
		} `json:"series"`
		Movie *struct {
			ID int64 `json:"id"`
		} `json:"movie"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return "", fmt.Errorf("bad JSON: %w", err)
	}
	_ = e.st.SetKV(ctx, arrHookSeenKV+instance, strconv.FormatInt(time.Now().Unix(), 10))
	e.notifyArr(ctx, instance, body)
	go e.upgradeAfterImport(context.WithoutCancel(ctx), instance, body)
	go e.dvrDupesAfterImport(context.WithoutCancel(ctx), instance, body)
	it := arrHookItem{instance: instance}
	switch {
	case ev.Series != nil:
		it.kind, it.id = "series", ev.Series.ID
	case ev.Movie != nil:
		it.kind, it.id = "movie", ev.Movie.ID
	}
	switch ev.Type {
	case "Test":
		return "test received", nil
	case "Grab", "Health", "HealthRestored", "ApplicationUpdate", "ManualInteractionRequired":
		return "nothing to update", nil // the library hasn't changed
	}
	if it.id <= 0 {
		return "nothing to update", nil
	}
	deleted := ev.Type == "SeriesDelete" || ev.Type == "MovieDelete"
	h := &e.hooks
	h.mu.Lock()
	if h.pending == nil {
		h.pending = map[arrHookItem]bool{}
	}
	h.pending[it] = deleted
	if h.timer == nil {
		h.timer = time.AfterFunc(arrHookWait, e.flushArrHooks)
	}
	h.mu.Unlock()
	return "queued", nil
}

func (e *Engine) flushArrHooks() {
	h := &e.hooks
	h.mu.Lock()
	todo := h.pending
	h.pending, h.timer = nil, nil
	h.mu.Unlock()
	for it, deleted := range todo {
		if e.ctx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(e.ctx, 90*time.Second)
		err := e.refreshArrItem(ctx, it, deleted)
		cancel()
		if err != nil {
			e.log.Warn("arr webhook: could not update a title", "instance", it.instance, "id", it.id, "err", err)
		}
	}
}

// refreshArrItem reads one series or movie again and keeps it. A title the
// instance no longer has is marked as gone.
func (e *Engine) refreshArrItem(ctx context.Context, it arrHookItem, deleted bool) error {
	if deleted {
		return e.st.MarkArrItemDeleted(ctx, it.instance, it.id)
	}
	a, err := e.arr(it.instance)
	if err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	err = a.do(ctx, http.MethodGet, "/"+it.kind+"/"+strconv.FormatInt(it.id, 10), nil, nil, &raw)
	if errors.Is(err, errNotFound) {
		return e.st.MarkArrItemDeleted(ctx, it.instance, it.id)
	}
	if err != nil {
		return err
	}
	_, err = e.saveArrItem(ctx, it.instance, it.kind, raw)
	return err
}

// ---------- adding the webhook to each instance ----------

// ArrHook is where one instance stands.
type ArrHook struct {
	Instance string `json:"instance"`
	Kind     string `json:"kind"`
	State    string `json:"state"` // on | off | moved | error
	// Partial: the webhook is on but leaves out some of what the app can
	// report (it was added before notifications used it).
	Partial  bool   `json:"partial,omitempty"`
	Problem  string `json:"problem,omitempty"` // plain sentence when State is error
	LastSeen int64  `json:"last_seen,omitempty"`
}

func hookField(n map[string]any, name string) string {
	fields, _ := n["fields"].([]any)
	for _, f := range fields {
		m, _ := f.(map[string]any)
		if m["name"] == name {
			v, _ := m["value"].(string)
			return v
		}
	}
	return ""
}

func setHookField(n map[string]any, name string, value any) {
	fields, _ := n["fields"].([]any)
	for _, f := range fields {
		if m, _ := f.(map[string]any); m["name"] == name {
			m["value"] = value
			return
		}
	}
	n["fields"] = append(fields, map[string]any{"name": name, "value": value})
}

// hookLeavesOut reports whether a webhook has something the app supports
// switched off.
func hookLeavesOut(n map[string]any) bool {
	for k, v := range n {
		if ok, _ := v.(bool); ok && strings.HasPrefix(k, "supportsOn") {
			if on, _ := n["on"+strings.TrimPrefix(k, "supportsOn")].(bool); !on {
				return true
			}
		}
	}
	return false
}

// findHook returns this app's webhook in an instance, if it has one.
func (a arrClient) findHook(ctx context.Context) (map[string]any, error) {
	var list []map[string]any
	if err := a.do(ctx, http.MethodGet, "/notification", nil, nil, &list); err != nil {
		return nil, err
	}
	for _, n := range list {
		if n["implementation"] == "Webhook" && strings.Contains(hookField(n, "url"), arrHookPath) {
			return n, nil
		}
	}
	return nil, nil
}

// ArrHooks reports, for every instance, whether it sends its changes here.
// base is this app's private address.
func (e *Engine) ArrHooks(ctx context.Context, base string) []ArrHook {
	out := make([]ArrHook, len(e.cfg.Arr))
	var wg sync.WaitGroup
	for i, in := range e.cfg.Arr {
		out[i] = ArrHook{Instance: in.Name, Kind: in.Kind}
		if v, _ := e.st.GetKV(ctx, arrHookSeenKV+in.Name); v != "" {
			out[i].LastSeen, _ = strconv.ParseInt(v, 10, 64)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			n, err := arrClient{in}.findHook(cctx)
			switch {
			case err != nil:
				out[i].State, out[i].Problem = "error", "Can't reach "+in.Name+" right now."
			case n == nil:
				out[i].State = "off"
			case hookField(n, "url") == ArrHookURL(base, in.Name, e.cfg.WebhookToken):
				out[i].State = "on"
				out[i].Partial = hookLeavesOut(n)
			default:
				out[i].State = "moved" // set up for an older address or token
			}
		}()
	}
	wg.Wait()
	return out
}

// SetArrHook adds this app's webhook to an instance, or points an existing
// one at the current address. The instance tests the address before saving,
// so success means it can reach this app.
func (e *Engine) SetArrHook(ctx context.Context, instance, base string) error {
	a, err := e.arr(instance)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	n, err := a.findHook(ctx)
	if err != nil {
		return fmt.Errorf("can't reach %s right now", instance)
	}
	method, path := http.MethodPut, ""
	if n == nil {
		var schema []map[string]any
		if err := a.do(ctx, http.MethodGet, "/notification/schema", nil, nil, &schema); err != nil {
			return fmt.Errorf("can't reach %s right now", instance)
		}
		for _, s := range schema {
			if s["implementation"] == "Webhook" {
				n = s
			}
		}
		if n == nil {
			return fmt.Errorf("%s has no webhook connection to add", instance)
		}
		method = http.MethodPost
		delete(n, "id")
		delete(n, "presets")
		n["name"] = arrHookName
	} else {
		id, _ := n["id"].(float64)
		path = "/" + strconv.Itoa(int(id))
	}
	setHookField(n, "url", ArrHookURL(base, instance, e.cfg.WebhookToken))
	setHookField(n, "method", 1) // POST
	// Everything the app can report is switched on: what changes the
	// library and what is only worth announcing.
	for k, v := range n {
		if ok, _ := v.(bool); ok && strings.HasPrefix(k, "supportsOn") {
			n["on"+strings.TrimPrefix(k, "supportsOn")] = true
		}
	}
	if _, has := n["includeHealthWarnings"]; has {
		n["includeHealthWarnings"] = true
	}
	if err := a.do(ctx, method, "/notification"+path, nil, n, nil); err != nil {
		// The reply can quote the address, which holds the private token.
		e.log.Warn("arr webhook: instance would not save it", "instance", instance)
		return fmt.Errorf("%s couldn't reach BackTrackarr at %s. Check the private address, then try again", instance, base)
	}
	return nil
}
