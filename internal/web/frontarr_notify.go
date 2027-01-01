package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// Discord, for Frontarr, through BackTrackarr. Frontarr holds no Discord
// token and no webhook address: it asks here which channels there are, asks
// for one to be added, and hands over a message to post. The addresses and
// the bot token never leave BackTrackarr.

type frontarrChannel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type frontarrDiscordChannel struct {
	DiscordID string `json:"discord_id"`
	Name      string `json:"name"`
	Category  string `json:"category,omitempty"`
	// Channel is the id to send to when it is already in the list.
	Channel string `json:"channel,omitempty"`
}

type frontarrDiscordServer struct {
	Name     string                   `json:"name"`
	Channels []frontarrDiscordChannel `json:"channels"`
}

// frontarrChannels lists the channels messages can go to, and, when a bot
// token is set, every text channel Discord shows the bot.
func (s *Server) frontarrChannels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	set := s.eng.NotifySettings(ctx)
	out := []frontarrChannel{}
	byDiscord := map[string]string{}
	for _, c := range set.Channels {
		out = append(out, frontarrChannel{ID: c.ID, Name: c.Name})
		if c.DiscordID != "" {
			byDiscord[c.DiscordID] = c.ID
		}
	}
	res := map[string]any{"channels": out, "bot": set.BotToken != "", "discord": []frontarrDiscordServer{}}
	if set.BotToken != "" {
		dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		servers, err := s.eng.DiscordServersKept(dctx)
		if err != nil {
			res["problem"] = err.Error()
		}
		list := []frontarrDiscordServer{}
		for _, sv := range servers {
			row := frontarrDiscordServer{Name: sv.Name, Channels: []frontarrDiscordChannel{}}
			for _, c := range sv.Channels {
				row.Channels = append(row.Channels, frontarrDiscordChannel{DiscordID: c.ID, Name: c.Name, Category: c.Category, Channel: byDiscord[c.ID]})
			}
			list = append(list, row)
		}
		res["discord"] = list
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, res)
}

// frontarrUseChannel adds a Discord channel to the list, making its webhook
// if there isn't one, and answers with the channel to send to.
func (s *Server) frontarrUseChannel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DiscordID string `json:"discord_id"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil || strings.TrimSpace(in.DiscordID) == "" {
		jsonFail(w, http.StatusBadRequest, "discord_id is the Discord channel to add")
		return
	}
	ch, err := s.eng.DiscordUseChannel(r.Context(), strings.TrimSpace(in.DiscordID))
	if err != nil {
		jsonFail(w, http.StatusBadRequest, "Not added: "+err.Error()+".")
		return
	}
	s.log.Info("discord channel added for frontarr", "channel", ch.Name)
	writeJSON(w, frontarrChannel{ID: ch.ID, Name: ch.Name})
}

// frontarrBackups tells Frontarr how BackTrackarr's own backups stand.
func (s *Server) frontarrBackups(w http.ResponseWriter, r *http.Request) {
	at, good := s.eng.BackupStatus(r.Context())
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]any{"last_at": at, "last_good": good, "every_hours": s.cfg.BackupInterval().Hours()})
}

// frontarrNotify posts one message from Frontarr to a channel in the list,
// or, with an event, announces it as one of BackTrackarr's own notices.
func (s *Server) frontarrNotify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Channel     string `json:"channel"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Link        string `json:"link"`
		Mention     string `json:"mention"`
		Color       int    `json:"color"`
		Event       string `json:"event"` // recorded or record_failed, in place of a channel
		Show        string `json:"show"`  // what was recorded, so it can be hidden from
		Movie       string `json:"movie"` // those who may not see it
		Fields      []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"fields"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in) != nil {
		jsonFail(w, http.StatusBadRequest, "bad request")
		return
	}
	if strings.TrimSpace(in.Title) == "" {
		jsonFail(w, http.StatusBadRequest, "a message needs a title")
		return
	}
	if in.Event != "" { // news for BackTrackarr to announce its own way
		if in.Event != "recorded" && in.Event != "record_failed" {
			jsonFail(w, http.StatusBadRequest, "no such event")
			return
		}
		n := core.Notice{Event: in.Event, Title: in.Title, Description: in.Description, Dedupe: in.Title + "|" + in.Description}
		if in.Show != "" {
			n.About = &core.NoticeAbout{Kind: "show", Title: in.Show}
		} else if in.Movie != "" {
			n.About = &core.NoticeAbout{Kind: "movie", Title: in.Movie}
		}
		writeJSON(w, map[string]bool{"taken": s.eng.TakeRecording(r.Context(), n)})
		return
	}
	known := false
	for _, c := range s.eng.NotifySettings(r.Context()).Channels {
		known = known || c.ID == in.Channel
	}
	if !known {
		jsonFail(w, http.StatusNotFound, "no such channel")
		return
	}
	if in.Color < 0 || in.Color > 0xffffff {
		in.Color = 0
	}
	n := core.Notice{Event: "frontarr", From: "Frontarr", Channel: in.Channel, Mention: strings.TrimSpace(in.Mention), Color: in.Color,
		Title: in.Title, Description: in.Description, Link: strings.TrimSpace(in.Link)}
	for _, f := range in.Fields {
		n.Fields = append(n.Fields, [2]string{f.Name, f.Value})
	}
	s.eng.Notify(n) // queued: it goes out in order with everything else
	writeJSON(w, map[string]bool{"queued": true})
}
