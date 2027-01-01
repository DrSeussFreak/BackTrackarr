package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
)

// Plex touches its items all the time: a refresh that finds nothing new still
// moves an item's update time and the time in its picture addresses, and
// online scores drift. Keeping an earlier version for each of those filled
// the database with copies of the same thing: 43,734 of them on a real
// server, most of what it grew by in a month.

// touched are the fields of a Plex record that change without anyone
// changing the title. Your own rating (userRating) is not one of them.
var touched = []string{"updatedAt", "viewCount", "lastViewedAt", "viewOffset", "skipCount", "viewedLeafCount", "lastRatedAt", "OnDeck",
	"rating", "audienceRating", "Rating", "ratingCount",
	"UltraBlurColors"} // worked out from the poster

// people are the parts of a record whose photos are links to an online
// service, which changes them as it likes. Who they are still counts.
var people = []string{"Role", "Director", "Writer", "Producer"}

// pictureStamp is the time at the end of a picture's address, such as
// /library/metadata/12/thumb/1766000000.
var pictureStamp = regexp.MustCompile(`^(/[^?]*/(?:thumb|art|banner|theme|composite|clearLogo|squareArt|image)/)\d+$`)

// essence is a Plex record without what Plex changes by itself, in a fixed
// order, so two records that mean the same are the same bytes. A record that
// can't be read is its own essence.
func essence(raw []byte) []byte {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return raw
	}
	if m, ok := v.(map[string]any); ok {
		for _, k := range touched {
			delete(m, k)
		}
		for _, k := range people {
			without(m[k], "thumb")
		}
		without(m["Image"], "alt") // the title again
	}
	b, err := json.Marshal(unstamp(v))
	if err != nil {
		return raw
	}
	return b
}

// without drops one field from everything in a list.
func without(list any, field string) {
	l, _ := list.([]any)
	for _, x := range l {
		if m, ok := x.(map[string]any); ok {
			delete(m, field)
		}
	}
}

// unstamp drops the times from picture addresses and which audio or subtitle
// track was last picked, which Plex moves with every play.
func unstamp(v any) any {
	switch t := v.(type) {
	case map[string]any:
		delete(t, "selected")
		for k, x := range t {
			t[k] = unstamp(x)
		}
	case []any:
		for i, x := range t {
			t[i] = unstamp(x)
		}
	case string:
		if strings.HasPrefix(t, "/") {
			return pictureStamp.ReplaceAllString(t, "$1")
		}
	}
	return v
}

// listEssence is a list's essence: its record's, and its items.
func listEssence(meta []byte, items []ListItem) string {
	var b []byte
	for i, it := range items {
		it.Position = i // the order is what counts
		j, _ := json.Marshal(it)
		b = append(append(b, j...), '\n')
	}
	return digest(essence(nonEmptyJSON(meta)), b)
}

// versionEssence is the essence of a kept version, "" when it can't be read.
func versionEssence(kind string, data []byte) string {
	raw, err := unpack(data)
	if err != nil || len(raw) == 0 {
		return ""
	}
	if kind == "item" {
		return digest(essence(raw))
	}
	var snap struct {
		List  json.RawMessage `json:"list"`
		Items []ListItem      `json:"items"`
	}
	if json.Unmarshal(raw, &snap) != nil {
		return ""
	}
	return listEssence(snap.List, snap.Items)
}

// VersionCount is how many earlier versions are kept.
func (s *Store) VersionCount(ctx context.Context) (n int64, err error) {
	err = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM plex_versions`).Scan(&n)
	return n, err
}

// TidyResult is what TidyVersions did.
type TidyResult struct {
	Looked, Removed, Bytes int64
	// Differ counts, for each detail of a Plex record ("Media.Part.file"), the
	// kept versions of titles it differs in. It says what still fills the
	// database when most versions stay.
	Differ map[string]int
}

// differing names the details in which two records differ. Lists count as
// one: "Role.tag" is any person's name.
func differing(a, b any, at string, out map[string]bool) {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok && bok {
		for _, m := range []map[string]any{am, bm} {
			for k := range m {
				name := strings.TrimPrefix(at+"."+k, ".")
				_, ina := am[k]
				_, inb := bm[k]
				switch {
				case ina && inb:
					differing(am[k], bm[k], name, out)
				default:
					out[name] = true
				}
			}
		}
		return
	}
	as, aok := a.([]any)
	bs, bok := b.([]any)
	if aok && bok {
		if len(as) != len(bs) {
			out[at] = true
			return
		}
		for i := range as {
			differing(as[i], bs[i], at, out)
		}
		return
	}
	if !reflect.DeepEqual(a, b) {
		out[at] = true
	}
}

// record is an item's essence, read.
func record(packed []byte) any {
	raw, err := unpack(packed)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var v any
	_ = json.Unmarshal(essence(raw), &v)
	return v
}

// TidyVersions removes the earlier versions that are the same as the one
// after them, or as the title is now. Every different version stays, as does
// any that can't be read. each is told how far it is, now and then.
func (s *Store) TidyVersions(ctx context.Context, each func(TidyResult)) (TidyResult, error) {
	var res TidyResult
	type ref struct {
		kind string
		id   int64
	}
	var refs []ref
	rows, err := s.DB.QueryContext(ctx, `SELECT DISTINCT kind, ref_id FROM plex_versions ORDER BY kind, ref_id`)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.kind, &r.id); err != nil {
			rows.Close()
			return res, err
		}
		refs = append(refs, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	for i, r := range refs {
		if err := s.tidyOne(ctx, r.kind, r.id, &res); err != nil {
			return res, err
		}
		if each != nil && i%500 == 499 {
			each(res)
		}
	}
	return res, nil
}

func (s *Store) tidyOne(ctx context.Context, kind string, id int64, res *TidyResult) error {
	defer s.archGen.Add(1)
	after, err := s.essenceNow(ctx, kind, id)
	if err != nil {
		return err
	}
	var next any // the version after, or the item as it is now
	if kind == "item" {
		var data []byte
		if s.DB.QueryRowContext(ctx, `SELECT data FROM plex_items WHERE id=?`, id).Scan(&data) == nil {
			next = record(data)
		}
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT id, data FROM plex_versions WHERE kind=? AND ref_id=? ORDER BY captured_at DESC, id DESC`, kind, id)
	if err != nil {
		return err
	}
	var drop []int64
	for rows.Next() {
		var v int64
		var data []byte
		if err := rows.Scan(&v, &data); err != nil {
			rows.Close()
			return err
		}
		res.Looked++
		e := versionEssence(kind, data)
		if e != "" && e == after {
			drop = append(drop, v)
			res.Bytes += int64(len(data))
		} else if kind == "item" {
			this := record(data)
			if this != nil && next != nil {
				fields := map[string]bool{}
				differing(this, next, "", fields)
				if res.Differ == nil {
					res.Differ = map[string]int{}
				}
				for f := range fields {
					res.Differ[f]++
				}
			}
			next = this
		}
		after = e
	}
	rows.Close()
	if err := rows.Err(); err != nil || len(drop) == 0 {
		return err
	}
	tx, err := s.begin(ctx) // waits its turn behind a long writer
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, v := range drop {
		if _, err := tx.ExecContext(ctx, `DELETE FROM plex_versions WHERE id=?`, v); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	res.Removed += int64(len(drop))
	return nil
}

// essenceNow is the essence of an item or list as it is kept now, "" when
// there is none.
func (s *Store) essenceNow(ctx context.Context, kind string, id int64) (string, error) {
	q := `SELECT data FROM plex_lists WHERE id=?`
	if kind == "item" {
		q = `SELECT data FROM plex_items WHERE id=?`
	}
	var data []byte
	err := s.DB.QueryRowContext(ctx, q, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	raw, err := unpack(data)
	if err != nil {
		return "", nil // unreadable: nothing is the same as it
	}
	if kind == "item" {
		if len(raw) == 0 {
			return "", nil
		}
		return digest(essence(raw)), nil
	}
	items, err := s.listItemsTx(ctx, s.DB, id)
	if err != nil {
		return "", err
	}
	return listEssence(raw, items), nil
}
