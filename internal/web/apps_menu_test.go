package web

import (
	"os"
	"regexp"
	"testing"
	"time"
)

func TestEveryDur(t *testing.T) {
	for d, want := range map[time.Duration]string{time.Hour: "every hour", 90 * time.Minute: "every 90 minutes", 2 * time.Hour: "every 2 hours",
		24 * time.Hour: "every day", time.Minute: "every minute"} {
		if got := everyDur(d); got != want {
			t.Errorf("%s: got %q, want %q", d, got, want)
		}
	}
}

// The apps draw their own Admin menu. It has to list what the website's does,
// and hide each page from the same people.
func TestAppsHaveTheAdminMenu(t *testing.T) {
	b, err := os.ReadFile("templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	var menu []byte // the last of the bar's menus
	for _, m := range regexp.MustCompile(`(?s)<details class="adminmenu.*?</details>`).FindAll(b, -1) {
		menu = m
	}
	links := regexp.MustCompile(`<a href="(/[a-z/]*)"[^>]*>([^<]+)`).FindAllStringSubmatch(regexp.MustCompile(`\{\{.*?\}\}`).ReplaceAllString(string(menu), ""), -1)
	if len(links) < 15 {
		t.Fatalf("found only %d links in the website's menu", len(links))
	}
	for file, entry := range map[string]string{
		"../../apps/mac/State.swift":                                      `WebPlace\(title: "%s", path: "%s", note: "[^"]*"(?:, perm: "([a-z.]+)")?\)`,
		"../../apps/android/src/com/drseussfreak/backtrackarr/Screens.kt": `Place\("%s", "[^"]*", "%s", (?:null|"([a-z.]+)")\)`,
	} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range links {
			path, name := l[1], regexp.MustCompile(`\s+$`).ReplaceAllString(l[2], "")
			m := regexp.MustCompile(fillPattern(entry, name, path)).FindSubmatch(src)
			if m == nil {
				t.Errorf("%s has no %s (%s) in its Admin menu", file, name, path)
				continue
			}
			want := routePerms["GET "+path]
			if want == permAnyone {
				want = ""
			}
			if string(m[1]) != want {
				t.Errorf("%s shows %s to those who may %q, the website to those who may %q", file, name, m[1], want)
			}
		}
	}
}

// fillPattern puts a name and a path where the pattern has %s.
func fillPattern(entry, name, path string) string {
	out := entry
	for _, v := range []string{name, path} {
		loc := regexp.MustCompile(`%s`).FindStringIndex(out)
		out = out[:loc[0]] + regexp.QuoteMeta(v) + out[loc[1]:]
	}
	return out
}
