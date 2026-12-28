package core

import (
	"testing"
	"unicode/utf8"
)

func TestTidy(t *testing.T) {
	for in, want := range map[string]string{
		"1 new plays, 21 already there, 1 ratings, 1 other records kept": "1 new play, 21 already there, 1 rating, 1 other record kept",
		"done: 1 items checked, 1 lists (1 changed)":                     "done: 1 item checked, 1 list (1 changed)",
		"read 1 history entries, 1 new plays":                            "read 1 history entry, 1 new play",
		"3 ratings read, 1 libraries couldn't be read":                   "3 ratings read, 1 library couldn't be read",
		"1 books or games, 1 new reads or plays":                         "1 book or game, 1 new read or play",
		"1 of 1 files":                                                   "1 of 1 file",
		"steam: 1 games":                                                 "steam: 1 game",
		"11 plays, 1,001 plays, 2.1 hours, 101 titles":                   "11 plays, 1,001 plays, 2.1 hours, 101 titles",
		"Season 1 episodes":                                              "Season 1 episodes",
		"1 series, 1 play":                                               "1 series, 1 play",
		"Not saved: that address is wrong..":                             "Not saved: that address is wrong.",
		"starting...":                                                    "starting...",
		"":                                                               "",
	} {
		if got := Tidy(in); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

func TestCutKeepsWholeLetters(t *testing.T) {
	for n := range 8 {
		if got := Cut("Amélie é", n); !utf8.ValidString(got) || len(got) > n {
			t.Errorf("%d: %q", n, got)
		}
	}
	if got := Cut("Amélie", 50); got != "Amélie" {
		t.Errorf("short text changed: %q", got)
	}
}
