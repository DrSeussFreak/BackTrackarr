package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Reading your Discord channels. A webhook can only post to the one channel
// it was made in, and has to be made by hand. With a bot of your own that
// you invite to your server, BackTrackarr can list the channels and make
// the webhook itself, so a channel is picked from a list. The bot is only
// used for those two things; messages still go out through webhooks.

// DiscordAPI is Discord's API. A var so tests use a stand-in.
var DiscordAPI = "https://discord.com/api/v10"

// discordInvitePerms: View Channels and Manage Webhooks, all the bot needs.
const discordInvitePerms = "536871936"

// DiscordServer is one server the bot is in, with its text channels.
type DiscordServer struct {
	ID, Name string
	Channels []DiscordChannel
}

// DiscordChannel is one channel messages can be sent to.
type DiscordChannel struct {
	ID, Name, Category string
}

func (e *Engine) discordDo(ctx context.Context, token, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, DiscordAPI+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bot "+token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return errors.New("couldn't reach Discord")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("Discord didn't accept the bot token")
	case resp.StatusCode == http.StatusForbidden:
		return errors.New("the bot isn't allowed to do that there. Give it Manage Webhooks in that channel")
	case resp.StatusCode == http.StatusTooManyRequests:
		return errors.New("Discord asked to slow down. Try again in a minute")
	case resp.StatusCode >= 300:
		return fmt.Errorf("Discord refused it (%d)", resp.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

// discordFullPerms is Administrator: the bot then sees every channel, the
// private ones included, without being let into each by hand.
const discordFullPerms = "8"

// DiscordInviteFull is DiscordInvite's link asking for full access. Used on
// a server the bot is already in, it raises the bot's access there.
func (e *Engine) DiscordInviteFull(ctx context.Context) (string, error) {
	link, err := e.DiscordInvite(ctx)
	return strings.Replace(link, "permissions="+discordInvitePerms, "permissions="+discordFullPerms, 1), err
}

// DiscordInvite is the link that adds the bot to a server with just the
// permissions it needs.
func (e *Engine) DiscordInvite(ctx context.Context) (string, error) {
	token := e.NotifySettings(ctx).BotToken
	if token == "" {
		return "", errors.New("no bot token yet")
	}
	var me struct {
		ID string `json:"id"`
	}
	if err := e.discordDo(ctx, token, http.MethodGet, "/users/@me", nil, &me); err != nil {
		return "", err
	}
	return "https://discord.com/oauth2/authorize?client_id=" + me.ID + "&scope=bot&permissions=" + discordInvitePerms, nil
}

// DiscordServers lists the servers the bot is in and their text channels.
func (e *Engine) DiscordServers(ctx context.Context) ([]DiscordServer, error) {
	token := e.NotifySettings(ctx).BotToken
	if token == "" {
		return nil, nil
	}
	var guilds []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := e.discordDo(ctx, token, http.MethodGet, "/users/@me/guilds", nil, &guilds); err != nil {
		return nil, err
	}
	var out []DiscordServer
	for _, g := range guilds {
		var chans []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Type     int    `json:"type"`
			Position int    `json:"position"`
			Parent   string `json:"parent_id"`
		}
		if err := e.discordDo(ctx, token, http.MethodGet, "/guilds/"+g.ID+"/channels", nil, &chans); err != nil {
			return nil, err
		}
		cats := map[string]string{}
		catPos := map[string]int{}
		for _, c := range chans {
			if c.Type == 4 { // a category
				cats[c.ID], catPos[c.ID] = c.Name, c.Position
			}
		}
		sort.SliceStable(chans, func(a, b int) bool {
			if pa, pb := catPos[chans[a].Parent], catPos[chans[b].Parent]; pa != pb {
				return pa < pb
			}
			return chans[a].Position < chans[b].Position
		})
		s := DiscordServer{ID: g.ID, Name: g.Name}
		for _, c := range chans {
			if c.Type == 0 || c.Type == 5 { // text and announcement channels
				s.Channels = append(s.Channels, DiscordChannel{ID: c.ID, Name: c.Name, Category: cats[c.Parent]})
			}
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(a, b int) bool { return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name) })
	return out, nil
}

// DiscordUseChannel makes (or finds) BackTrackarr's webhook in a channel and
// adds the channel to the list notifications can go to. A channel already
// in the list is returned as it is, so this is safe to call whenever a
// channel is needed.
func (e *Engine) DiscordUseChannel(ctx context.Context, channelID string) (NotifyChannel, error) {
	ch, err := e.discordUseChannel(ctx, channelID)
	return ch, err
}

func (e *Engine) discordUseChannel(ctx context.Context, channelID string) (none NotifyChannel, err error) {
	set := e.NotifySettings(ctx)
	if set.BotToken == "" {
		return none, errors.New("no bot token yet")
	}
	for _, c := range set.Channels {
		if c.DiscordID != "" && c.DiscordID == channelID {
			return c, nil
		}
	}
	servers, err := e.DiscordServers(ctx)
	if err != nil {
		return none, err
	}
	name := ""
	for _, s := range servers {
		for _, c := range s.Channels {
			if c.ID == channelID {
				name = "#" + c.Name
				if len(servers) > 1 {
					name += " (" + s.Name + ")"
				}
			}
		}
	}
	if name == "" {
		return none, errors.New("that channel isn't one the bot can see")
	}
	type hook struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Token string `json:"token"`
	}
	var have []hook
	var use hook
	if err := e.discordDo(ctx, set.BotToken, http.MethodGet, "/channels/"+channelID+"/webhooks", nil, &have); err != nil {
		return none, err
	}
	for _, h := range have {
		if h.Name == "BackTrackarr" && h.Token != "" {
			use = h
		}
	}
	if use.ID == "" {
		if err := e.discordDo(ctx, set.BotToken, http.MethodPost, "/channels/"+channelID+"/webhooks", map[string]string{"name": "BackTrackarr"}, &use); err != nil {
			return none, err
		}
	}
	if use.ID == "" || use.Token == "" {
		return none, errors.New("Discord didn't give back a webhook")
	}
	hookURL := "https://discord.com/api/webhooks/" + use.ID + "/" + use.Token
	for i, c := range set.Channels {
		if c.URL == hookURL { // already in the list, pasted by hand
			set.Channels[i].DiscordID = channelID
			return set.Channels[i], e.SetNotifySettings(ctx, set)
		}
	}
	ch := NotifyChannel{ID: newNotifyID(), Name: name, URL: hookURL, DiscordID: channelID}
	set.Channels = append(set.Channels, ch)
	return ch, e.SetNotifySettings(ctx, set)
}

// How long Discord's answer is shown again: asked in the background when it is
// older than discordFresh, waited for when older than discordKept.
const (
	discordFresh = 30 * time.Second
	discordKept  = 10 * time.Minute
)

// keptServers is what Discord answered last, for one bot.
type keptServers struct {
	mu      sync.Mutex
	token   string
	at      time.Time
	servers []DiscordServer
	asking  bool
}

// DiscordServersKept is DiscordServers for a page: Discord is asked about each
// server in turn, over a second with several, so the last answer is shown and
// a new one fetched for the next visit.
func (e *Engine) DiscordServersKept(ctx context.Context) ([]DiscordServer, error) {
	k, token := &e.notes.servers, e.NotifySettings(ctx).BotToken
	k.mu.Lock()
	age := time.Since(k.at)
	if token != "" && k.token == token && age < discordKept {
		defer k.mu.Unlock()
		if age > discordFresh && !k.asking {
			k.asking = true
			go func() {
				bg, stop := context.WithTimeout(e.ctx, 30*time.Second)
				defer stop()
				servers, err := e.DiscordServers(bg)
				k.mu.Lock()
				defer k.mu.Unlock()
				if k.asking = false; err != nil {
					k.at = time.Time{} // the next visit asks, and shows what is wrong
				} else if k.token == token {
					k.at, k.servers = time.Now(), servers
				}
			}()
		}
		return k.servers, nil
	}
	k.mu.Unlock()
	servers, err := e.DiscordServers(ctx)
	if err == nil {
		k.mu.Lock()
		k.token, k.at, k.servers = token, time.Now(), servers
		k.mu.Unlock()
	}
	return servers, err
}
