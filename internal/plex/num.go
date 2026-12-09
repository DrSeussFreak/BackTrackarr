package plex

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// Num is a number Plex sometimes sends as text ("8.0" instead of 8.0), as
// userRating does in /status/sessions on some servers. Text that isn't a
// number, empty text and null all read as 0, so one odd field never stops
// a whole list from being read.
type Num float64

func (n *Num) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		b = []byte(s)
	}
	if len(b) == 0 || string(b) == "null" {
		*n = 0
		return nil
	}
	f, err := strconv.ParseFloat(string(b), 64)
	if err != nil {
		*n = 0
		return nil
	}
	*n = Num(f)
	return nil
}
