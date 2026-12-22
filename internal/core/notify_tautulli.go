package core

import (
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
)

// Tautulli's webhook sends an empty message unless a JSON body is typed in
// for every trigger, one by one. ConnectTautulli does that typing through
// Tautulli's own API, and tautulliNotice reads what then arrives.

var tautulliTriggers = []ArrTriggerInfo{
	{"error", "Playback error", "A stream failed to start or stopped with an error.", 0xf85149},
	{"buffer", "Buffering", "Someone's stream keeps stopping to buffer.", 0xd29922},
	{"concurrent", "Too many streams at once", "Someone went over Tautulli's limit for streams at the same time.", 0xd29922},
	{"device", "New device", "Someone played from a device Tautulli hasn't seen before.", 0xd29922},
	{"down", "Plex down or back up", "The Plex server or its remote access stopped answering, or came back.", 0xf85149},
	{"update", "Updates available", "A new version of Plex or of Tautulli is out.", 0x58a6ff},
	{"health", "Tautulli problems", "Tautulli's database is damaged, or its Plex sign-in ran out.", 0xf85149},
	{"play", "Started playing", "Someone started something. Off unless you tick it.", 0x3fb950},
	{"stop", "Stopped, paused or resumed", "Someone stopped, paused or carried on. Off unless you tick it.", 0x8b949e},
	{"watched", "Watched", "Someone got far enough for it to count as watched. Off unless you tick it.", 0x3fb950},
	{"change", "Stream changed", "A stream switched between direct play and transcoding. Off unless you tick it.", 0x8b949e},
	{"added", "New in the library", "Something was added to Plex. Off unless you tick it: new episodes are already announced above.", 0xa371f7},
	{"other", "Anything else", "Any other message Tautulli sends here.", 0x58a6ff},
}

// quietUnlessTicked are the triggers that stay off until someone ticks
// them, because they are chatty or repeat what is announced elsewhere.
var quietUnlessTicked = map[string]bool{
	AppKeyPrefix + "plex|added":       true,
	AppKeyPrefix + "tautulli|play":    true,
	AppKeyPrefix + "tautulli|stop":    true,
	AppKeyPrefix + "tautulli|watched": true,
	AppKeyPrefix + "tautulli|change":  true,
	AppKeyPrefix + "tautulli|added":   true,
}

// QuietUnlessTicked reports whether a sender's trigger is off until chosen.
func QuietUnlessTicked(key, trigger string) bool { return quietUnlessTicked[key+"|"+trigger] }

// tautulliActions maps each of Tautulli's triggers to one here.
var tautulliActions = map[string]string{
	"on_play": "play", "on_stop": "stop", "on_pause": "stop", "on_resume": "stop", "on_watched": "watched",
	"on_error": "error", "on_buffer": "buffer", "on_change": "change", "on_concurrent": "concurrent",
	"on_newdevice": "device", "on_created": "added",
	"on_intdown": "down", "on_intup": "down", "on_extdown": "down", "on_extup": "down",
	"on_pmsupdate": "update", "on_plexpyupdate": "update",
	"on_plexpydbcorrupt": "health", "on_tokenexpired": "health",
}

// tautulliExtras are Tautulli's triggers that Connect it gives words to but
// doesn't switch on: someone may have ticked them in Tautulli by hand, and a
// ticked trigger with nothing under Data sends an empty message.
var tautulliExtras = map[string]string{"on_intro": "other", "on_credits": "other", "on_commercial": "other"}

// TautulliActionHeader carries the trigger's name on every message Tautulli
// sends here, so even one that arrives with no body says what happened.
const TautulliActionHeader = "X-BackTrackarr-Action"

func tautulliTrigger(action string) (string, bool) {
	if t, ok := tautulliActions[action]; ok {
		return t, true
	}
	t, ok := tautulliExtras[action]
	return t, ok
}

// tautulliHeaders is the JSON headers Tautulli is told to send for one trigger.
func tautulliHeaders(action string) string {
	b, _ := json.Marshal(map[string]string{TautulliActionHeader: action})
	return string(b)
}

const (
	tautulliWebhookAgent = "25" // Tautulli's id for its Webhook agent
	tautulliNotifierName = "BackTrackarr"
)

// tautulliBody is the JSON Tautulli is told to send for one trigger. Tautulli
// fills in each {name} itself, and escapes the values properly.
func tautulliBody(action string) string {
	b, _ := json.Marshal(map[string]string{
		"bt_action": action, "user": "{user}", "player": "{player}", "product": "{product}",
		"title": "{title}", "year": "{year}", "media_type": "{media_type}",
		"show": "{show_name}", "season": "{season_num00}", "episode": "{episode_num00}", "episode_name": "{episode_name}",
		"artist": "{artist_name}", "album": "{album_name}", "track": "{track_name}",
		"library": "{library_name}", "server": "{server_name}", "decision": "{transcode_decision}",
		"user_streams": "{user_streams}", "plex_update": "{update_version}", "tautulli_update": "{tautulli_update_version}",
		"reason": "{remote_access_reason}",
	})
	return string(b)
}

// tautulliCall is replaced in tests.
var tautulliCall = func(ctx context.Context, base string, form url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v2", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("Tautulli didn't answer")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var env struct {
		Response struct {
			Result  string          `json:"result"`
			Message string          `json:"message"`
			Data    json.RawMessage `json:"data"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return fmt.Errorf("Tautulli answered %d, which isn't its API", resp.StatusCode)
	}
	if env.Response.Result != "success" {
		if env.Response.Message != "" {
			return errors.New("Tautulli refused: " + env.Response.Message)
		}
		return errors.New("Tautulli refused the request: check its API key")
	}
	if out != nil && len(env.Response.Data) > 0 {
		_ = json.Unmarshal(env.Response.Data, out)
	}
	return nil
}

// ConnectTautulli makes, or brings up to date, a Webhook notification agent
// in Tautulli named BackTrackarr that reports every trigger here. It needs
// Tautulli's address and API key, and changes nothing else in Tautulli.
func (e *Engine) ConnectTautulli(ctx context.Context, hook string) error {
	base, key := e.cfg.TautulliURL, e.cfg.TautulliKey
	if base == "" || key == "" {
		return errors.New("add Tautulli's address and API key in Settings first")
	}
	type notifier struct {
		ID    int    `json:"id"`
		Agent string `json:"agent_name"`
		Name  string `json:"friendly_name"`
	}
	list := func() ([]notifier, error) {
		var out []notifier
		err := tautulliCall(ctx, base, url.Values{"apikey": {key}, "cmd": {"get_notifiers"}}, &out)
		return out, err
	}
	before, err := list()
	if err != nil {
		return err
	}
	id := 0
	had := map[int]bool{}
	for _, n := range before {
		had[n.ID] = true
		if n.Agent == "webhook" && n.Name == tautulliNotifierName {
			id = n.ID
		}
	}
	if id == 0 {
		if err := tautulliCall(ctx, base, url.Values{"apikey": {key}, "cmd": {"add_notifier_config"}, "agent_id": {tautulliWebhookAgent}}, nil); err != nil {
			return err
		}
		after, err := list()
		if err != nil {
			return err
		}
		for _, n := range after {
			if n.Agent == "webhook" && !had[n.ID] && n.ID > id {
				id = n.ID
			}
		}
		if id == 0 {
			return errors.New("Tautulli didn't add the webhook; add one by hand under Settings, Notification Agents")
		}
	}
	form := url.Values{"apikey": {key}, "cmd": {"set_notifier_config"}, "notifier_id": {strconv.Itoa(id)}, "agent_id": {tautulliWebhookAgent},
		"friendly_name": {tautulliNotifierName}, "webhook_hook": {hook}, "webhook_method": {"POST"}}
	for action := range tautulliActions {
		form.Set(action, "1")
		form.Set(action+"_subject", tautulliHeaders(action)) // a webhook's "subject" is its JSON headers
		form.Set(action+"_body", tautulliBody(action))
	}
	for action := range tautulliExtras { // words only: left as ticked or unticked in Tautulli
		form.Set(action+"_subject", tautulliHeaders(action))
		form.Set(action+"_body", tautulliBody(action))
	}
	if err := tautulliCall(ctx, base, form, nil); err != nil {
		return err
	}
	e.log.Info("tautulli webhook set", "notifier", id)
	return nil
}

// tautulliWords puts a trigger's name in words: "on_pmsupdate" is "pmsupdate".
func tautulliWords(action string) string {
	w := strings.ReplaceAll(strings.TrimPrefix(action, "on_"), "_", " ")
	if w == "" {
		return "a message"
	}
	return w
}

// tautulliEmpty is a message that came with no body: what the header says
// it was, or, with no header either, a notice that says so in words.
func tautulliEmpty(action string) (Notice, string, bool) {
	if action == "" {
		return Notice{}, "", false
	}
	b, _ := json.Marshal(map[string]string{"bt_action": action})
	return tautulliNotice(b)
}

// tautulliNotice reads a message in the shape ConnectTautulli asked for.
func tautulliNotice(body []byte) (Notice, string, bool) {
	var p map[string]string
	if json.Unmarshal(body, &p) != nil || p["bt_action"] == "" {
		return Notice{}, "", false
	}
	action := p["bt_action"]
	trigger, known := tautulliTrigger(action)
	if !known {
		trigger = "other" // a trigger Tautulli added since: still say which
	}
	what := p["title"]
	switch {
	case p["show"] != "":
		what = p["show"]
		if p["season"] != "" && p["episode"] != "" {
			what += " S" + p["season"] + "E" + p["episode"]
		}
		if p["episode_name"] != "" {
			what += ", " + p["episode_name"]
		}
	case p["artist"] != "" && p["track"] != "":
		what = p["artist"] + ", " + p["track"]
	case p["media_type"] == "movie" && p["year"] != "":
		what += " (" + p["year"] + ")"
	}
	if strings.TrimSpace(what) == "" {
		what = "something"
	}
	who := p["user"]
	if who == "" {
		who = "Someone"
	}
	n := Notice{Event: "app", Fields: [][2]string{{"From", "Tautulli"}}}
	for _, t := range tautulliTriggers {
		if t.ID == trigger {
			n.Color = t.Color
		}
	}
	playing := true
	switch action {
	case "on_play":
		n.Title = who + " started " + what
	case "on_stop":
		n.Title = who + " stopped " + what
	case "on_pause":
		n.Title = who + " paused " + what
	case "on_resume":
		n.Title = who + " carried on with " + what
	case "on_watched":
		n.Title = who + " watched " + what
	case "on_error":
		n.Title = "Playback error for " + who + ": " + what
	case "on_buffer":
		n.Title = who + " keeps buffering on " + what
	case "on_change":
		n.Title = who + "'s stream changed: " + what
		if p["decision"] != "" {
			n.Description = "Now: " + p["decision"] + "."
		}
	case "on_concurrent":
		n.Title = who + " has " + p["user_streams"] + " streams going at once"
		playing = false
	case "on_newdevice":
		n.Title = who + " is playing on a new device"
	case "on_created":
		n.Title, playing = "New in Plex: "+what, false
		if p["library"] != "" {
			n.Fields = append(n.Fields, [2]string{"Library", p["library"]})
		}
	case "on_intdown":
		n.Title, playing = "The Plex server isn't answering", false
	case "on_intup":
		n.Title, n.Color, playing = "The Plex server is back", 0x3fb950, false
	case "on_extdown":
		n.Title, n.Description, playing = "Plex remote access is down", p["reason"], false
	case "on_extup":
		n.Title, n.Color, playing = "Plex remote access is back", 0x3fb950, false
	case "on_pmsupdate":
		n.Title, playing = strings.TrimSpace("A Plex update is available "+p["plex_update"]), false
	case "on_plexpyupdate":
		n.Title, playing = strings.TrimSpace("A Tautulli update is available "+p["tautulli_update"]), false
	case "on_plexpydbcorrupt":
		n.Title, n.Description, playing = "Tautulli's database is damaged", "Open Tautulli and check its logs.", false
	case "on_tokenexpired":
		n.Title, n.Description, playing = "Tautulli's Plex sign-in has run out", "Open Tautulli and sign in to Plex again.", false
	case "on_intro":
		n.Title = who + " reached the intro of " + what
	case "on_credits":
		n.Title = who + " reached the credits of " + what
	case "on_commercial":
		n.Title = who + " reached an ad break in " + what
	default:
		n.Title, playing = "Tautulli: "+tautulliWords(action), false
	}
	if what == "something" && playing {
		n.Description = "Tautulli didn't say what was playing."
	}
	if playing && p["player"] != "" {
		n.Fields = append(n.Fields, [2]string{"Player", strings.TrimSpace(p["player"] + " " + p["product"])})
	}
	if p["server"] != "" {
		n.Fields = append(n.Fields, [2]string{"Server", p["server"]})
	}
	return n, trigger, true
}
