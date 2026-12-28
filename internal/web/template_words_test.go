package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

var (
	fieldTag  = regexp.MustCompile(`(?s)<(?:input|select|textarea)\b(?:"[^"]*"|\{\{.*?\}\}|[^>"])*>`)
	fieldID   = regexp.MustCompile(`\bid="([^"]+)"`)
	unseen    = regexp.MustCompile(`type="(?:hidden|submit|button)"|\shidden>`)
	countWord = regexp.MustCompile(`\{\{(?:num )?(?:len )?(?:\(i64 )?[.$][\w.]*\)?\}\}(?:</b>)? (?:titles|movies|shows|episodes|plays|items|days|hours|apps|files|books|games|lists|users|devices|requests|playlists|collections|backups|libraries|notices|kinds|pages|results)\b`)
)

func eachTemplate(t *testing.T, check func(name, text string)) {
	t.Helper()
	n := 0
	err := fs.WalkDir(assets, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(path, ".html") {
			return err
		}
		b, err := fs.ReadFile(assets, path)
		n++
		check(path, string(b))
		return err
	})
	if err != nil || n < 20 {
		t.Fatalf("read %d templates: %v", n, err)
	}
}

func lineOf(text string, at int) int { return strings.Count(text[:at], "\n") + 1 }

// A placeholder isn't a name: a screen reader needs a label.
func TestEveryFieldHasAName(t *testing.T) {
	eachTemplate(t, func(name, text string) {
		for _, at := range fieldTag.FindAllStringIndex(text, -1) {
			tag, before := text[at[0]:at[1]], text[:at[0]]
			if unseen.MatchString(tag) || strings.Contains(tag, "aria-label") || strings.Contains(tag, "title=") ||
				strings.LastIndex(before, "<label") > strings.LastIndex(before, "</label>") {
				continue
			}
			if id := fieldID.FindStringSubmatch(tag); id != nil && (strings.Contains(text, `for="`+id[1]+`"`) || id[1] == "{{$key}}") {
				continue
			}
			t.Errorf("%s:%d has no label: %s", name, lineOf(text, at[0]), tag)
		}
	})
}

// "1 plays" reads badly: write play{{s .N}}, or handle 1 on its own.
func TestCountsAllowForOne(t *testing.T) {
	eachTemplate(t, func(name, text string) {
		for _, at := range countWord.FindAllStringIndex(text, -1) {
			before := text[max(0, at[0]-60):at[0]]
			if i := strings.LastIndex(before, "{{else}}"); i >= 0 && !strings.Contains(before[i:], "{{end}}") && strings.Contains(text[max(0, at[0]-160):at[0]], " 1}}") {
				continue
			}
			if strings.Contains(before, "{{if gt ") || strings.HasSuffix(before, "The last ") {
				continue
			}
			t.Errorf("%s:%d: %s", name, lineOf(text, at[0]), text[at[0]:at[1]])
		}
	})
}
