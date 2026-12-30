package core

import (
	"context"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// plexByName finds Plex people by any name they go by, in lower case: their
// plex.tv username ("alice1987"), the name the server knows them by
// ("Alice"), and names combined into one person here. A name that could be
// two people is left out, so nobody is ever taken for someone else.
func (e *Engine) plexByName(ctx context.Context, users []PlexUser) map[string]PlexUser {
	own := map[string]int{}
	for i, u := range users {
		own[strings.ToLower(u.Name)] = i
	}
	const two = -1
	more := map[string]int{}
	add := func(name string, i int) {
		name = strings.ToLower(name)
		if _, taken := own[name]; taken || name == "" {
			return // someone's own username comes first
		}
		if j, known := more[name]; known && j != i {
			i = two
		}
		more[name] = i
	}
	for i, u := range users {
		add(u.ServerName, i)
	}
	find := func(name string) (int, bool) {
		if i, ok := own[strings.ToLower(name)]; ok {
			return i, true
		}
		i, ok := more[strings.ToLower(name)]
		return i, ok && i != two
	}
	type link struct {
		name string
		i    int
	}
	var links []link // found first, added after, so the order of a map can't matter
	for from, to := range e.st.Aliases(ctx) {
		if i, ok := find(from); ok {
			links = append(links, link{to, i})
		}
		if i, ok := find(to); ok {
			links = append(links, link{from, i})
		}
	}
	for _, l := range links {
		add(l.name, l.i)
	}
	out := map[string]PlexUser{}
	for name, i := range own {
		out[name] = users[i]
	}
	for name, i := range more {
		if i != two {
			out[name] = users[i]
		}
	}
	return out
}

// plexClients is plexByName with only what reads Plex as each of them.
func (e *Engine) plexClients(ctx context.Context, users []PlexUser) map[string]*plex.Client {
	out := map[string]*plex.Client{}
	for name, u := range e.plexByName(ctx, users) {
		out[name] = u.Client
	}
	return out
}
