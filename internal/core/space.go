package core

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

const (
	spaceKey  = "db_space"
	spaceDays = 31 // how far back "since" can look
)

// spacePoint is what took the database's space on one day.
type spacePoint struct {
	Day   string        `json:"d"`
	Parts []store.Space `json:"p"`
}

// SpaceRow is one kind of data, its size now and how much it changed.
type SpaceRow struct {
	Name          string
	Bytes, Change int64
}

// SpaceReport is what takes the database's space, biggest first. Since is
// the day changes are counted from, "" on the first day.
type SpaceReport struct {
	Day, Since string
	Rows       []SpaceRow
}

func (e *Engine) spacePoints(ctx context.Context) (pts []spacePoint) {
	if v, _ := e.st.GetKV(ctx, spaceKey); v != "" {
		_ = json.Unmarshal([]byte(v), &pts)
	}
	return pts
}

// trackSpace keeps one measurement a day.
func (e *Engine) trackSpace(ctx context.Context, now time.Time) error {
	parts, err := e.st.SpaceUsed(ctx)
	if err != nil {
		return err
	}
	pts, day := e.spacePoints(ctx), now.Format("2006-01-02")
	if n := len(pts); n > 0 && pts[n-1].Day == day {
		pts = pts[:n-1]
	}
	pts = append(pts, spacePoint{day, parts})
	b, err := json.Marshal(pts[max(0, len(pts)-spaceDays):])
	if err != nil {
		return err
	}
	return e.st.SetKV(context.WithoutCancel(ctx), spaceKey, string(b))
}

// Space is the last measurement, next to the oldest one kept. Nil before the
// first.
func (e *Engine) Space(ctx context.Context) *SpaceReport {
	pts := e.spacePoints(ctx)
	if len(pts) == 0 {
		return nil
	}
	last, first := pts[len(pts)-1], pts[0]
	r := &SpaceReport{Day: last.Day}
	was := map[string]int64{}
	if len(pts) > 1 {
		r.Since = first.Day
		for _, p := range first.Parts {
			was[p.Name] = p.Bytes
		}
	}
	for _, p := range last.Parts {
		row := SpaceRow{Name: p.Name, Bytes: p.Bytes}
		if r.Since != "" {
			row.Change = p.Bytes - was[p.Name]
		}
		r.Rows = append(r.Rows, row)
	}
	slices.SortFunc(r.Rows, func(a, b SpaceRow) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Name, b.Name))
	})
	return r
}
