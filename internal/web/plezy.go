package web

import (
	"context"
	"html/template"
	"net/url"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// plezyLink is a link that plays one item from this Plex server in Plezy, a
// free Plex player app: plezy://play?server=<machine identifier>&id=<rating
// key>, the form Plezy documents for "any item on one server". It is empty
// when the buttons are off, the item isn't in Plex, or it is on another server
// than the one connected now (an archive can hold an old server's items).
func plezyLink(on bool, machine string, ref core.PlexRef) template.URL {
	if !on || machine == "" || ref.Key == "" || ref.Server != machine {
		return ""
	}
	// The scheme and host are fixed and both values are escaped, so the
	// template may print it as a URL.
	return template.URL("plezy://play?server=" + url.QueryEscape(machine) + "&id=" + url.QueryEscape(ref.Key))
}

// plezyURL is plezyLink for this app's settings and Plex server.
func (s *Server) plezyURL(ctx context.Context, ref core.PlexRef) template.URL {
	if !s.cfg.PlezyButtons || ref.Key == "" {
		return "" // no need to ask Plex for its identifier
	}
	machine, _ := s.eng.MachineID(ctx)
	return plezyLink(true, machine, ref)
}

// setPlezy adds the page's Play in Plezy link, when it has one.
func (s *Server) setPlezy(ctx context.Context, data M, ref core.PlexRef) {
	if u := s.plezyURL(ctx, ref); u != "" {
		data["Plezy"] = u
	}
	if plexKey.MatchString(ref.Key) && s.frontarrAddr() != "" {
		data["Frontarr"] = "/frontarr/play?key=" + ref.Key
	}
}
