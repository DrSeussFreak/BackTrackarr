package web

import "github.com/DrSeussFreak/BackTrackarr/internal/core"

// The channel pickers list every Discord channel the bot can read, under the
// same categories and in the same order as Discord shows them, whether
// BackTrackarr already posts there or not. Channels from a pasted webhook
// that isn't one of those come first, under "Other channels".

type pickOption struct {
	Value, Label string
	InUse        bool // BackTrackarr already posts there
}

type pickGroup struct {
	Label   string
	Options []pickOption
}

// channelGroups builds the picker's groups. A channel already in the list
// has its own id as the value; any other has discordPick and Discord's id,
// and is added when the form is saved.
func channelGroups(chans []core.NotifyChannel, servers []core.DiscordServer) []pickGroup {
	inUse := map[string]core.NotifyChannel{}
	for _, c := range chans {
		if c.DiscordID != "" {
			inUse[c.DiscordID] = c
		}
	}
	seen := map[string]bool{}
	var groups []pickGroup
	at := map[string]int{}
	for _, sv := range servers {
		for _, c := range sv.Channels {
			label := c.Category
			if label == "" {
				label = "No category"
			}
			if len(servers) > 1 {
				label = sv.Name + " · " + label
			}
			i, ok := at[label]
			if !ok {
				i = len(groups)
				at[label] = i
				groups = append(groups, pickGroup{Label: label})
			}
			o := pickOption{Value: discordPick + c.ID, Label: "#" + c.Name}
			if have, ok := inUse[c.ID]; ok {
				o.Value, o.InUse = have.ID, true
				seen[have.ID] = true
			}
			groups[i].Options = append(groups[i].Options, o)
		}
	}
	var other []pickOption
	for _, c := range chans {
		if !seen[c.ID] {
			other = append(other, pickOption{Value: c.ID, Label: c.Name, InUse: true})
		}
	}
	if len(other) > 0 {
		label := "Other channels"
		if len(groups) == 0 {
			label = "Your channels"
		}
		groups = append([]pickGroup{{Label: label, Options: other}}, groups...)
	}
	return groups
}
