package web

import (
	"context"
	"strings"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// Each person sees only the notices about titles they may see: a notice
// whose title is only in Plex libraries hidden from them, or in a section
// they may not use, is left out of the notification center, its JSON, the
// bell's count and the phone's notices. A line of the digest about such a
// title is taken out of it. A notice about no title shows as before.

// noticeHider decides for one person. nil hides nothing.
type noticeHider struct {
	p        permSet
	sections map[string]bool // sections they may not use
	lf       *libFilter      // for notices logged before places were kept
}

func (s *Server) noticeHiderFor(ctx context.Context, p permSet) *noticeHider {
	if p.admin {
		return nil
	}
	h := &noticeHider{p: p, sections: s.withDenied(ctx, p.user, map[string]bool{}), lf: s.libFilterFor(ctx, p)}
	if len(h.sections) == 0 && len(p.hiddenLibs) == 0 {
		return nil
	}
	return h
}

func (h *noticeHider) placeHidden(pl core.NoticePlace) bool {
	if pl.Section != "" && h.sections[pl.Section] {
		return true
	}
	if len(pl.Libs) == 0 {
		return false
	}
	for _, id := range pl.Libs {
		if !h.p.libHidden(id) {
			return false
		}
	}
	return true
}

// see is the notice as this person may see it; false leaves it out.
func (h *noticeHider) see(l core.NoticeLog) (core.NoticeLog, bool) {
	if h == nil {
		return l, true
	}
	if h.placeHidden(l.Place) {
		return l, false
	}
	if len(l.Place.Libs) == 0 && l.Place.Section == "" && l.URL != "" && h.lf != nil {
		// Logged before places were kept: go by the title its link names.
		if a := core.AboutLink(l.URL); a != nil && a.Kind != "media" && h.lf.kind(a.Kind, a.Title, a.Year) {
			return l, false
		}
	}
	if len(l.Lines) > 0 {
		lines := strings.Split(l.Description, "\n")
		if len(lines) == len(l.Lines) {
			var keep []string
			for i, line := range lines {
				if !h.placeHidden(l.Lines[i]) {
					keep = append(keep, line)
				}
			}
			if len(keep) == 0 {
				return l, false
			}
			l.Description = strings.Join(keep, "\n")
		}
	}
	return l, true
}

// noticesFor is the latest notices, newest first, as this person may see
// them. Notices of a muted kind are left out, whenever they came in: muting
// means not hearing of it again. Critical ones always show.
func (s *Server) noticesFor(ctx context.Context, p permSet) []core.NoticeLog {
	all := s.eng.RecentNotices(ctx)
	h := s.noticeHiderFor(ctx, p)
	look, muted := s.eng.NoticeLook(ctx), map[string]bool{}
	out := make([]core.NoticeLog, 0, len(all))
	for _, l := range all {
		if !l.Critical && l.Mute != "" {
			off, known := muted[l.Mute]
			if !known {
				off = s.eng.KindMuted(look, l.Mute)
				muted[l.Mute] = off
			}
			if off {
				continue
			}
		}
		if l, ok := h.see(l); ok {
			out = append(out, l)
		}
	}
	return out
}

// noticeFor is one notice, if this person may see it.
func (s *Server) noticeFor(ctx context.Context, p permSet, id int64) (core.NoticeLog, bool) {
	l, ok := s.eng.NoticeByID(ctx, id)
	if !ok {
		return l, false
	}
	return s.noticeHiderFor(ctx, p).see(l)
}
