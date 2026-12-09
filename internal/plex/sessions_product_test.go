package plex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The player app comes from /status/sessions: Plezy says "Plezy"; a player
// that sends no product leaves it blank.
func TestSessionsReadPlayerProduct(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/status/sessions" {
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		w.Write([]byte(`{"MediaContainer":{"size":2,"Metadata":[
			{"ratingKey":"10","type":"episode","sessionKey":"1","Player":{"title":"Office TV","state":"playing","machineIdentifier":"dev-1","product":"Plezy"}},
			{"ratingKey":"11","type":"movie","sessionKey":"2","Player":{"title":"Den","state":"paused","machineIdentifier":"dev-2"}}]}}`))
	}))
	defer srv.Close()
	list, err := NewClient(srv.URL, "tok").Sessions(context.Background())
	if err != nil || len(list) != 2 {
		t.Fatalf("sessions %v %v", list, err)
	}
	if p := list[0].Player; p == nil || p.Title != "Office TV" || p.Product != "Plezy" {
		t.Fatalf("Plezy session: %+v", p)
	}
	if p := list[1].Player; p == nil || p.Title != "Den" || p.Product != "" {
		t.Fatalf("session without a product: %+v", p)
	}
}
