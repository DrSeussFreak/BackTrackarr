package web

import (
	"strings"
	"testing"
	"time"
)

func TestSoonWhenUsesTheViewersZone(t *testing.T) {
	old := time.Local
	t.Cleanup(func() { time.Local = old })
	chicago, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Skip("no time zone data")
	}
	time.Local = chicago
	// 01:30 UTC tomorrow is 7:30 pm today in Chicago: "today", not "tomorrow".
	now := time.Now().In(chicago)
	tonight := time.Date(now.Year(), now.Month(), now.Day(), 19, 30, 0, 0, chicago)
	if got := soonWhen(tonight.Unix(), false); !strings.HasPrefix(got, "today 7:30 pm") {
		t.Errorf("tonight: %q", got)
	}
	// A movie's release date stays the date Radarr gives, whatever the zone.
	release := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	if got := soonWhen(release.Unix(), true); !strings.Contains(got, "Mon Dec 14") {
		t.Errorf("movie release: %q", got)
	}
}
