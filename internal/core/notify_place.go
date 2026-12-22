package core

import (
	"context"
	"net/url"
	"strconv"
	"strings"
)

// Where a notice's title lives, so the notification center can leave out,
// for each person, the notices about titles hidden from them: the Plex
// libraries holding it, or a section of BackTrackarr (books, comics). It
// is worked out once, when the notice is logged.

// NoticeAbout is the title a notice is about: kind is show, movie,
// artist, book or comic.
type NoticeAbout struct {
	Kind, Title string
	Year        int
}

// NoticePlace is where a notice's title lives. Empty: it isn't about a
// title, or the title isn't in any library the archive knows.
type NoticePlace struct {
	Libs    []string `json:"libs,omitempty"`    // Plex library ids holding it
	Section string   `json:"section,omitempty"` // a BackTrackarr section it belongs to
}

func (p NoticePlace) empty() bool { return len(p.Libs) == 0 && p.Section == "" }

// AboutLink reads the title from a link to it here: a show's page, a movie
// search or a title page.
func AboutLink(link string) *NoticeAbout {
	u, err := url.Parse(link)
	if err != nil {
		return nil
	}
	q := u.Query()
	switch {
	case strings.HasSuffix(u.Path, "/show") && q.Get("t") != "":
		return &NoticeAbout{Kind: "show", Title: q.Get("t")}
	case strings.HasSuffix(u.Path, "/find") && q.Get("kind") == "movie" && q.Get("q") != "":
		return &NoticeAbout{Kind: "movie", Title: q.Get("q")}
	case strings.HasPrefix(u.Path, "/title/"):
		if id, err := strconv.ParseInt(strings.TrimPrefix(u.Path, "/title/"), 10, 64); err == nil {
			return &NoticeAbout{Kind: "media", Year: int(id)}
		}
	}
	return nil
}

// placeOf finds where one title lives.
func (e *Engine) placeOf(ctx context.Context, a *NoticeAbout) NoticePlace {
	if a == nil {
		return NoticePlace{}
	}
	switch a.Kind {
	case "book", "audiobook":
		return NoticePlace{Section: "books"}
	case "comic":
		return NoticePlace{Section: "comics"}
	case "game":
		return NoticePlace{Section: "games"}
	case "media":
		libs, _ := e.st.MediaLibraries(ctx, int64(a.Year))
		return NoticePlace{Libs: libs}
	case "episode":
		a = &NoticeAbout{Kind: "show", Title: a.Title}
	}
	return NoticePlace{Libs: e.st.NamedLibraries(ctx, a.Kind, a.Title, a.Year)}
}

// noticePlaces is where a notice's title lives and, for a notice listing
// several (the digest), where each line's does.
func (e *Engine) noticePlaces(ctx context.Context, n Notice) (NoticePlace, []NoticePlace) {
	about := n.About
	if about == nil && n.URL != "" {
		about = AboutLink(n.URL)
	}
	place := e.placeOf(ctx, about)
	var lines []NoticePlace
	any := false
	for i := range n.Lines {
		p := e.placeOf(ctx, &n.Lines[i])
		any = any || !p.empty()
		lines = append(lines, p)
	}
	if !any {
		lines = nil
	}
	return place, lines
}
