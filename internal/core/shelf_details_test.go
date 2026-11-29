package core

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

func TestComicAndBookDetails(t *testing.T) {
	old := cvGap
	cvGap = 0
	t.Cleanup(func() { cvGap = old })
	ctx := context.Background()
	hits := map[string]int{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits[r.URL.Path]++
		q := r.URL.Query()
		switch r.URL.Path {
		case "/cv/volumes/":
			if q.Get("api_key") != "cvkey" || r.Header.Get("User-Agent") == "" || q.Get("filter") != "name:Saga" {
				http.Error(w, "bad request", 400)
				return
			}
			io.WriteString(w, `{"status_code":1,"error":"OK","results":[
				{"id":1,"name":"Saga","start_year":"1988","publisher":{"name":"Other House"}},
				{"id":2,"name":"Saga","start_year":"2012","publisher":{"name":"Image"}},
				{"id":3,"name":"Saga of the Swamp Thing","start_year":"1982","publisher":{"name":"DC"}},
				{"id":4,"name":"Saga","start_year":"2030","publisher":{"name":"Image"}}]}`)
		case "/cv/issues/":
			if q.Get("filter") != "volume:2,issue_number:7" {
				io.WriteString(w, `{"status_code":1,"error":"OK","results":[]}`)
				return
			}
			fmt.Fprintf(w, `{"status_code":1,"error":"OK","results":[{"id":555,"name":"Chapter Seven","description":"<p>Hazel&#39;s family <b>runs</b>.</p><p>Again.</p>",
				"cover_date":"2012-11-01","store_date":"2012-11-14","image":{"medium_url":"%s/cv/img/saga7.jpg"}}]}`, srv.URL)
		case "/cv/issue/4000-555/":
			io.WriteString(w, `{"status_code":1,"error":"OK","results":{"person_credits":[{"name":"Brian K. Vaughan","role":"writer"},{"name":"Fiona Staples","role":"artist"}]}}`)
		case "/cv/img/saga7.jpg", "/gb/cover.jpg":
			w.Write(tinyPNG)
		case "/gb/volumes":
			switch q.Get("q") {
			case "isbn:9780441172719":
				fmt.Fprintf(w, `{"items":[{"volumeInfo":{"title":"Dune","authors":["Frank Herbert"],"publisher":"Ace","publishedDate":"1990-09-01","description":"A desert planet.","pageCount":535,"categories":["Fiction"],"imageLinks":{"thumbnail":"%s/gb/cover.jpg"}}}]}`, srv.URL)
			default:
				io.WriteString(w, `{"items":[{"volumeInfo":{"title":"A Completely Different Book","authors":["Someone"],"description":"Not it."}}]}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := &config.Config{ComicVineKey: "cvkey", ComicVineURL: srv.URL + "/cv", GoogleBooksURL: srv.URL + "/gb", DataDir: t.TempDir()}
	eng, _, _ := testEngine(t, newFakePlex("srvA"), cfg)

	saga := store.Comic{Series: "Saga", Issue: "007", Publisher: "Image", ReleaseDate: "2012-11-14"}
	info := eng.ComicInfo(ctx, saga)
	if info.From != "Comic Vine" || info.Summary != "Hazel's family runs. Again." || info.Tagline != "Chapter Seven" || info.Released != "2012-11-14" ||
		strings.Join(info.Cast, "; ") != "Brian K. Vaughan (writer); Fiona Staples (artist)" || !strings.HasPrefix(info.Poster, "/art/cover/") {
		t.Fatalf("Saga #7: %+v", info)
	}
	// Asked once: the answer is kept.
	eng.ComicInfo(ctx, saga)
	if hits["/cv/volumes/"] != 1 || hits["/cv/issues/"] != 1 || hits["/cv/issue/4000-555/"] != 1 {
		t.Fatalf("Comic Vine should be asked once: %v", hits)
	}
	// An issue Comic Vine doesn't have: empty, and not asked again.
	for i := 0; i < 2; i++ {
		if x := eng.ComicInfo(ctx, store.Comic{Series: "Saga", Issue: "999", Publisher: "Image", ReleaseDate: "2013-01-01"}); !x.Empty() {
			t.Fatalf("unknown issue: %+v", x)
		}
	}
	if hits["/cv/issues/"] != 2 {
		t.Fatalf("a miss should be remembered: %v", hits)
	}
	// The cover comes through this app and is kept on disk.
	name := strings.TrimPrefix(info.Poster, "/art/cover/")
	for i := 0; i < 2; i++ {
		if _, typ, err := eng.Art(ctx, "cover", name); err != nil || typ != "image/png" {
			t.Fatalf("cover: %v %s", err, typ)
		}
	}
	if hits["/cv/img/saga7.jpg"] != 1 {
		t.Fatalf("the cover should be fetched once: %v", hits)
	}
	// Only addresses a lookup returned can be fetched.
	if _, _, err := eng.Art(ctx, "cover", "00000000000000000000"); err == nil {
		t.Fatal("an unknown cover name must be refused")
	}
	eng.st.SetKV(ctx, coverKV+"aaaaaaaaaaaaaaaaaaaa", "https://evil.example/x.jpg")
	if _, _, err := eng.Art(ctx, "cover", "aaaaaaaaaaaaaaaaaaaa"); err == nil {
		t.Fatal("a cover on an unknown host must be refused")
	}

	// Books: by ISBN when there is one.
	dune := eng.BookInfo(ctx, store.ShelfItem{MediaType: "book", Title: "Dune", Creator: "Frank Herbert", ISBN: "978-0-441-17271-9"})
	if dune.From != "Google Books" || dune.Pages != 535 || dune.Studio != "Ace" || dune.Cast[0] != "Frank Herbert" || dune.Poster == "" {
		t.Fatalf("Dune: %+v", dune)
	}
	// By name, a different book that happened to come back is not used.
	if x := eng.BookInfo(ctx, store.ShelfItem{MediaType: "audiobook", Title: "Project Hail Mary", Creator: "Andy Weir"}); !x.Empty() {
		t.Fatalf("a wrong match was used: %+v", x)
	}
	if x := eng.BookInfo(ctx, store.ShelfItem{MediaType: "game", Title: "Dune"}); !x.Empty() {
		t.Fatal("games aren't looked up as books")
	}

	// Without a Comic Vine key nothing is asked.
	cfg2 := &config.Config{ComicVineURL: srv.URL + "/cv", GoogleBooksURL: srv.URL + "/gb", DataDir: t.TempDir()}
	eng2, _, _ := testEngine(t, newFakePlex("srvB"), cfg2)
	before := hits["/cv/volumes/"]
	if x := eng2.ComicInfo(ctx, saga); !x.Empty() || hits["/cv/volumes/"] != before {
		t.Fatal("no key: Comic Vine must not be called")
	}
}
