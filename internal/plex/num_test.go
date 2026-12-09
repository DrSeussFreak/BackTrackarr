package plex

import (
	"encoding/json"
	"testing"
)

// Some Plex servers send userRating as text in /status/sessions; that one
// field used to stop Now Playing from reading the whole list.
func TestUserRatingAsTextOrNumber(t *testing.T) {
	raw := `{"MediaContainer":{"Metadata":[
		{"title":"A","userRating":8},
		{"title":"B","userRating":"7.5"},
		{"title":"C","userRating":""},
		{"title":"D","userRating":null},
		{"title":"E","userRating":"n/a"},
		{"title":"F"}]}}`
	var out struct {
		MediaContainer struct {
			Metadata []Metadata `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	want := []float64{8, 7.5, 0, 0, 0, 0}
	for i, m := range out.MediaContainer.Metadata {
		if float64(m.UserRating) != want[i] {
			t.Errorf("%s: got %v, want %v", m.Title, m.UserRating, want[i])
		}
	}
	b, _ := json.Marshal(Metadata{UserRating: 9})
	var back Metadata
	if err := json.Unmarshal(b, &back); err != nil || back.UserRating != 9 {
		t.Fatalf("round trip: %s %v", b, err)
	}
}
