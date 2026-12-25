package core

import (
	"context"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
)

// archivePlayed copies the item being played into the Plex archive when the
// archive doesn't hold it yet, or holds it as something else. The archive is
// refreshed about once an hour, so a file added since then (tonight's new
// episode) is unknown to it: auto-delete would say "Plex doesn't list it" and
// the episode's page would have nothing from Plex until the next refresh.
// It is one small request, only for an item the archive lacks; a failure
// changes nothing, since the regular refresh still picks the item up.
func (e *Engine) archivePlayed(ctx context.Context, md *plex.Metadata) {
	if e.plex == nil || md.RatingKey == "" || (md.Type != "movie" && md.Type != "episode") {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	machine, err := e.MachineID(ctx)
	if err != nil {
		return
	}
	have, err := e.st.GetItemByKey(ctx, machine, md.RatingKey)
	if err != nil {
		return
	}
	if have != nil && have.DeletedAt == 0 && (!strings.HasPrefix(md.GUID, "plex://") || have.GUID == md.GUID) {
		return
	}
	var n archiveCounts
	sec := plex.Section{Key: md.LibrarySectionID.String(), Title: md.LibrarySectionTitle}
	if err := e.archiveItems(ctx, machine, sec, []string{md.RatingKey}, &n); err != nil {
		e.log.Warn("a newly played item couldn't be added to the Plex archive; the next refresh will add it", "err", err)
		return
	}
	e.log.Info("added a newly played item to the Plex archive ahead of the refresh", "kind", md.Type, "found", n.changed > 0)
}
