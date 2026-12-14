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
	"time"
)

// Reading your Discord channels. A webhook can only post to the one channel
// it was made in, and has to be made by hand. With a bot of your own that
// you invite to your server, BackTrackarr can list the channels and make
// the webhook itself, so a channel is picked from a list. The bot is only
// used for those two things; messages still go out through webhooks.

// discordAPI is Discord's API. A var so tests use a stand-in.
var discordAPI = "https://discord.com/api/v10"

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
	req, err := http.NewRequestWithContext(ctx, method, discordAPI+path, body)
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
// adds the channel to the list notifications can go to. It returns the name
// it was added under.
func (e *Engine) DiscordUseChannel(ctx context.Context, channelID string) (string, error) {
	set := e.NotifySettings(ctx)
	if set.BotToken == "" {
		return "", errors.New("no bot token yet")
	}
	servers, err := e.DiscordServers(ctx)
	if err != nil {
		return "", err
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
		return "", errors.New("that channel isn't one the bot can see")
	}
	type hook struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Token string `json:"token"`
	}
	var have []hook
	var use hook
	if err := e.discordDo(ctx, set.BotToken, http.MethodGet, "/channels/"+channelID+"/webhooks", nil, &have); err != nil {
		return "", err
	}
	for _, h := range have {
		if h.Name == "BackTrackarr" && h.Token != "" {
			use = h
		}
	}
	if use.ID == "" {
		if err := e.discordDo(ctx, set.BotToken, http.MethodPost, "/channels/"+channelID+"/webhooks", map[string]string{"name": "BackTrackarr"}, &use); err != nil {
			return "", err
		}
	}
	if use.ID == "" || use.Token == "" {
		return "", errors.New("Discord didn't give back a webhook")
	}
	hookURL := "https://discord.com/api/webhooks/" + use.ID + "/" + use.Token
	for _, c := range set.Channels {
		if c.URL == hookURL {
			return c.Name, nil // already in the list
		}
	}
	set.Channels = append(set.Channels, NotifyChannel{Name: name, URL: hookURL})
	return name, e.SetNotifySettings(ctx, set)
}
