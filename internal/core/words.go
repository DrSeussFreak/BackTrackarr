package core

import (
	"regexp"
	"strings"
)

// oneOf finds "1" followed by a plural, with up to one word between.
var oneOf = regexp.MustCompile(`\b1 (?:(?:new|other|earlier|more|show or album|comic|history) )?` +
	`(?:reads or plays|books or games|other records|other sessions|` +
	`plays|titles|movies|shows|episodes|items|games|books|comics|albums|ratings|rows|lists|libraries|records|files|backups|values|settings|sessions|expired sign-ins|entries|minutes|hours|days|times|reads|recommendations|notices|apps|playlists|collections|recordings|people)\b`)

// ownNumber are words that a 1 belongs to: "Season 1 episodes" is no count.
var ownNumber = regexp.MustCompile(`(?i)(?:season|episode|part|volume|chapter|book|page|radarr|sonarr|disc|[.,#$:/-]) ?$`)

// Tidy words a message for the person who reads it: "1 plays" becomes
// "1 play", and a sentence that quotes another ends in one full stop.
func Tidy(msg string) string {
	var b strings.Builder
	last := 0
	for _, at := range oneOf.FindAllStringIndex(msg, -1) {
		if before := msg[:at[0]]; ownNumber.MatchString(before) && !strings.HasSuffix(before, ", ") && !strings.HasSuffix(before, ": ") {
			continue
		}
		b.WriteString(msg[last:at[0]])
		words := strings.Split(msg[at[0]:at[1]], " ")
		for i, w := range words {
			words[i] = oneWord(w)
		}
		b.WriteString(strings.Join(words, " "))
		last = at[1]
	}
	b.WriteString(msg[last:])
	msg = b.String()
	if strings.HasSuffix(msg, "..") && !strings.HasSuffix(msg, "...") {
		msg = msg[:len(msg)-1]
	}
	return msg
}

func oneWord(w string) string {
	switch {
	case w == "people":
		return "person"
	case w == "movies":
		return "movie"
	case strings.HasSuffix(w, "ies"):
		return strings.TrimSuffix(w, "ies") + "y"
	}
	return strings.TrimSuffix(w, "s")
}

// Cut shortens s to at most n bytes without splitting a letter.
func Cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}
