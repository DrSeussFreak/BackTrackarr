package core

import (
	"strings"
	"testing"
)

func TestEachAppHasItsOwnWords(t *testing.T) {
	label := func(kind, id string) string {
		for _, tr := range TriggersFor(kind) {
			if tr.ID == id {
				return tr.Label
			}
		}
		return ""
	}
	for _, kind := range []string{"lidarr", "readarr", "prowlarr"} {
		for _, tr := range TriggersFor(kind) {
			if s := strings.ToLower(tr.Label + " " + tr.Help); strings.Contains(s, "show") || strings.Contains(s, "movie") || strings.Contains(s, "episode") {
				t.Errorf("%s talks about shows or movies: %q", kind, tr.Label)
			}
		}
	}
	if label("lidarr", "added") != "Artist or album added" || label("sonarr", "added") != "Show added" || label("radarr", "file_deleted") != "Movie file deleted" {
		t.Error("wrong words")
	}
	if label("prowlarr", "import") != "" || label("prowlarr", "health") == "" {
		t.Error("Prowlarr offers what it never sends, or lacks what it does")
	}
	if len(TriggersFor("anything")) != len(ArrTriggers) {
		t.Error("an unknown app should get every trigger")
	}
}
