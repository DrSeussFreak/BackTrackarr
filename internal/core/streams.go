package core

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/plex"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// StreamMode says how Plex is sending a live session: the file as it is,
// repackaged (picture and sound untouched, new container), or converted.
func StreamMode(md *plex.Metadata) string {
	t := md.TranscodeSession
	switch {
	case t == nil:
		return store.StreamDirect
	case strings.EqualFold(t.VideoDecision, "transcode") || strings.EqualFold(t.AudioDecision, "transcode"):
		return store.StreamConverted
	}
	return store.StreamRepack
}

// noteStreams keeps how each live session is being sent, for the reports.
// Sessions in private libraries are noted like any other: the reports leave
// out what is hidden from whoever looks.
func (e *Engine) noteStreams(ctx context.Context, live []plex.Metadata) {
	for i := range live {
		md := &live[i]
		if md.Type != "movie" && md.Type != "episode" && md.Type != "track" {
			continue
		}
		id := md.SessionKey
		if md.Session != nil && md.Session.ID != "" {
			id = md.Session.ID
		}
		if id == "" || md.RatingKey == "" {
			continue
		}
		st := store.Stream{Key: id + "|" + md.RatingKey, GUID: md.GUID, Kind: md.Type, Title: md.Title, Show: md.GrandparentTitle,
			Section: md.LibrarySectionID.String(), Mode: StreamMode(md)}
		if md.User != nil {
			st.User = md.User.Title
		}
		if md.Player != nil {
			st.Player, st.Product = md.Player.Title, md.Player.Product
		}
		if err := e.st.NoteStream(ctx, st); err != nil {
			e.log.Warn("reports: couldn't note a stream", "err", err)
			return
		}
	}
}

// Disk is one disk as Sonarr or Radarr sees it.
type Disk struct {
	Path  string `json:"path"`
	Free  int64  `json:"free"`
	Total int64  `json:"total"`
}

// Disks asks each Sonarr and Radarr for its disks, each disk once. An app
// that doesn't answer in time is left out.
func (e *Engine) Disks(ctx context.Context) []Disk {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	type answer []struct {
		Path  string `json:"path"`
		Free  int64  `json:"freeSpace"`
		Total int64  `json:"totalSpace"`
	}
	ch := make(chan answer, len(e.cfg.Arr))
	for _, in := range e.cfg.Arr {
		go func(a arrClient) {
			var out answer
			a.do(ctx, "GET", "/diskspace", nil, nil, &out)
			ch <- out
		}(arrClient{in})
	}
	seen := map[[2]int64]bool{}
	disks := []Disk{}
	for range e.cfg.Arr {
		for _, d := range <-ch {
			k := [2]int64{d.Total, d.Free >> 30} // the same disk under two paths: same size, same room to the GB
			if d.Total <= 0 || seen[k] {
				continue
			}
			seen[k] = true
			disks = append(disks, Disk{Path: d.Path, Free: d.Free, Total: d.Total})
		}
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].Path < disks[j].Path })
	return disks
}
