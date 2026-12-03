package core

import "testing"

func TestOnlyRecordingsAreDeletedAsDVR(t *testing.T) {
	sonarr := map[string]bool{"jeopardy! (1984)": true, "andor": true}
	for path, ok := range map[string]bool{
		"/recordings/Jeopardy! (1984)/Season 43/Jeopardy! S43E57.ts":        false, // Sonarr's folder
		"/data/tv/Andor/Season 2/Andor - S02E01.mkv":                        false,
		"/data/dvr/Jeopardy!/Season 43/Jeopardy! (1984) - S43E57.mkv":       false, // not .ts
		"/data/dvr/Jeopardy!/Season 43/Jeopardy! (1984) - S43E57.ts":        true,
		"/data/dvr/WGN Morning News/Season 2026/WGN Morning News - 2026.TS": true,
		"": false,
	} {
		if got := dvrFileProblem(path, sonarr) == ""; got != ok {
			t.Errorf("%q: deletable=%v, want %v (%s)", path, got, ok, dvrFileProblem(path, sonarr))
		}
	}
}
