package sevenzip

import (
	"bytes"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/memlimit"
)

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.7z")
	big := make([]byte, 3<<20+7)
	rand.Read(big[:1<<20]) // part random, part zeros: both compress paths
	text := []byte(strings.Repeat("watched,2026-11-29,Severance\n", 5000))
	w, err := Create(path, "ABCD-EFGH-Ünï")
	if err != nil {
		t.Fatal(err)
	}
	mod := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	for _, f := range []struct {
		name string
		data []byte
		enc  bool
	}{{"README.txt", []byte("Open me first.\n"), false}, {"backtrackarr.db", big, true}, {"csv/history.csv", text, true}, {"one.txt", []byte("x"), true}} {
		if err := w.Add(f.name, mod, bytes.NewReader(f.data), f.enc); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Add("empty", mod, bytes.NewReader(nil), true); err == nil {
		t.Fatal("an empty file must be refused")
	}
	// A failed add ends the archive rather than leaving a half-written one in use.
	if err := w.Close(); err == nil {
		t.Fatal("close after a failed add must fail")
	}
	os.Remove(path)

	w, _ = Create(path, "ABCD-EFGH-Ünï")
	w.Add("README.txt", mod, strings.NewReader("Open me first.\n"), false)
	w.Add("backtrackarr.db", mod, bytes.NewReader(big), true)
	w.Add("csv/history.csv", mod, bytes.NewReader(text), true)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !IsArchive(path) {
		t.Fatal("should be recognised as a 7z archive")
	}
	r, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if len(r.Files) != 3 || r.Files[1].Name != "backtrackarr.db" || r.Files[1].Size != int64(len(big)) || !r.Files[1].Encrypted || r.Files[0].Encrypted {
		t.Fatalf("index: %+v", r.Files)
	}
	var got bytes.Buffer
	if err := r.Extract("backtrackarr.db", "ABCD-EFGH-Ünï", &got); err != nil || !bytes.Equal(got.Bytes(), big) {
		t.Fatalf("database didn't come back whole: %v", err)
	}
	got.Reset()
	if err := r.Extract("README.txt", "", &got); err != nil || got.String() != "Open me first.\n" {
		t.Fatalf("the readme opens without a password: %v %q", err, got.String())
	}
	if err := r.Extract("csv/history.csv", "wrong", io.Discard); !errors.Is(err, ErrPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	if err := r.Extract("csv/history.csv", "", io.Discard); !errors.Is(err, ErrPassword) {
		t.Fatalf("no password: %v", err)
	}

	// The encrypted part must not hold the plain text.
	raw, _ := os.ReadFile(path)
	if bytes.Contains(raw, []byte("Severance")) {
		t.Fatal("encrypted contents are readable in the file")
	}

	// Damage anywhere is caught.
	for _, at := range []int{40, len(raw) / 2, len(raw) - 10} {
		bad := append([]byte{}, raw...)
		bad[at] ^= 0x55
		p := filepath.Join(dir, "bad.7z")
		os.WriteFile(p, bad, 0o600)
		br, err := Open(p)
		if err == nil {
			for _, f := range br.Files {
				if e := br.Extract(f.Name, "ABCD-EFGH-Ünï", io.Discard); e != nil {
					err = e
				}
			}
			br.Close()
		}
		if err == nil {
			t.Fatalf("a changed byte at %d went unnoticed", at)
		}
	}
	// So is a file cut short.
	os.WriteFile(filepath.Join(dir, "cut.7z"), raw[:len(raw)-200], 0o600)
	if _, err := Open(filepath.Join(dir, "cut.7z")); err == nil {
		t.Fatal("a cut-off archive must not open")
	}
}

// The system's own archive tool must agree on the layout. It can't decrypt,
// so this covers the index, names, sizes and the unencrypted file.
func TestSystemToolReadsIt(t *testing.T) {
	tar, err := exec.LookPath("bsdtar")
	if err != nil {
		t.Skip("no bsdtar here")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "plain.7z")
	w, _ := Create(path, "")
	body := strings.Repeat("hello from BackTrackarr\n", 4000)
	w.Add("README.txt", time.Now(), strings.NewReader("Open me first.\n"), false)
	w.Add("csv/history.csv", time.Now(), strings.NewReader(body), false)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	list, err := exec.Command(tar, "-tf", path).CombinedOutput()
	if err != nil || !strings.Contains(string(list), "README.txt") || !strings.Contains(string(list), "csv/history.csv") {
		t.Fatalf("listing: %v %s", err, list)
	}
	out, err := exec.Command(tar, "-xOf", path, "csv/history.csv").Output()
	if err != nil || string(out) != body {
		t.Fatalf("extract: %v (%d bytes)", err, len(out))
	}
}

// With little memory (or Deflate asked for) files are stored with Deflate,
// and archives of both kinds open.
func TestDeflateAndLZMA2BothOpen(t *testing.T) {
	text := []byte(strings.Repeat("watched,2026-12-08,Normal People\n", 20000))
	for _, deflate := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "a.7z")
		w, err := Create(path, "PW")
		if err != nil {
			t.Fatal(err)
		}
		w.Deflate = deflate
		if err := w.Add("h.csv", time.Now(), bytes.NewReader(text), true); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		r, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if wantLZMA2 := !deflate && !memlimit.Small(); r.Files[0].e.lzma2 != wantLZMA2 {
			t.Fatalf("deflate=%v but lzma2=%v", deflate, r.Files[0].e.lzma2)
		}
		var out bytes.Buffer
		if err := r.Extract("h.csv", "PW", &out); err != nil || !bytes.Equal(out.Bytes(), text) {
			t.Fatalf("deflate=%v: %v", deflate, err)
		}
		r.Close()
	}
}
