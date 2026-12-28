package web

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
	"github.com/DrSeussFreak/BackTrackarr/internal/core"
	"github.com/DrSeussFreak/BackTrackarr/internal/store"
)

// What the center says after changing a pair talks about both, as "they".
func TestPairMessagesSayThey(t *testing.T) {
	cfg := &config.Config{More: config.MoreArrs{ProwlarrURL: "http://localhost:9696", ProwlarrKey: "k"}}
	st, err := store.Open(storeDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(cfg, st, core.New(context.Background(), cfg, st, nil, nil, log), log)
	ctx := context.Background()
	for do, want := range map[string]string{
		"mute":          "Muted \u201cHealth problem\u201d and \u201cHealth restored\u201d from Prowlarr. They aren't sent or shown anywhere until you turn them back on, unless something is critical.",
		"silent":        "they still arrive, without a sound",
		"pause:forever": "until you turn them back on.",
		"on":            "\u201cHealth problem\u201d and \u201cHealth restored\u201d from Prowlarr are on.",
	} {
		if msg, _ := s.setKind(ctx, "app:prowlarr|health", do); !strings.Contains(msg, want) {
			t.Errorf("%s: %q", do, msg)
		}
	}
	if msg, _ := s.setKind(ctx, "app:prowlarr|grab", "mute"); !strings.Contains(msg, "It isn't sent or shown anywhere until you turn it back on, unless something is critical.") {
		t.Errorf("one kind: %q", msg)
	}
}
