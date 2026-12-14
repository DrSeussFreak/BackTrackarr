package web

import (
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

func TestChannelGroupsFollowDiscord(t *testing.T) {
	chans := []core.NotifyChannel{{ID: "a", Name: "Pasted"}, {ID: "b", Name: "#plex", DiscordID: "d2"}}
	servers := []core.DiscordServer{{Name: "Home", Channels: []core.DiscordChannel{
		{ID: "d1", Name: "rules"}, {ID: "d2", Name: "plex", Category: "Media"}, {ID: "d3", Name: "radarr", Category: "Media"}, {ID: "d4", Name: "chat", Category: "Chatty"}}}}
	g := channelGroups(chans, servers)
	want := []struct {
		label string
		opts  []string
	}{{"Other channels", []string{"a"}}, {"No category", []string{"discord:d1"}}, {"Media", []string{"b", "discord:d3"}}, {"Chatty", []string{"discord:d4"}}}
	if len(g) != len(want) {
		t.Fatalf("%+v", g)
	}
	for i, w := range want {
		if g[i].Label != w.label || len(g[i].Options) != len(w.opts) {
			t.Fatalf("group %d: %+v", i, g[i])
		}
		for j, v := range w.opts {
			if g[i].Options[j].Value != v {
				t.Fatalf("group %d option %d: %+v", i, j, g[i].Options[j])
			}
		}
	}
	if !g[2].Options[0].InUse || g[2].Options[1].InUse {
		t.Error("in use not marked")
	}
}
