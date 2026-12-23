package web

import (
	"context"
	"fmt"
	"html"
	"net"
	"net/url"
	"sync"
	"time"
)

// ---- keeping Frontarr's address current by itself ----
//
// Every so often this app checks that Frontarr's home address still answers
// as the same Frontarr (it takes the key Frontarr gave). When it doesn't, it
// looks on the network for a Frontarr that does, and keeps that address
// quietly; the change is logged and shown on /frontarr/pair. Frontarr also
// tells its own addresses (see frontarrSelfAddresses).

var frontarrMoves = struct {
	sync.Mutex
	last  string // what happened last, for the pairing page
	at    time.Time
	tried time.Time
}{}

// KeepFrontarrCurrent runs until ctx ends.
func (s *Server) KeepFrontarrCurrent(ctx context.Context) {
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		s.frontarrRefind(c, false)
		s.frontarrWatch(c)
		cancel()
		t.Reset(15 * time.Minute)
	}
}

// frontarrRefind checks the home address and, when it's wrong, finds
// Frontarr again. It says what it changed ("" when nothing). Unless forced,
// a search runs at most every 10 minutes.
func (s *Server) frontarrRefind(ctx context.Context, force bool) string {
	home, key := s.frontarrHome(), s.frontarrKey()
	if key == "" || (home == "" && s.frontarrAway() == "") {
		return ""
	}
	if home != "" && s.frontarrIsOurs(ctx, home) {
		return ""
	}
	frontarrMoves.Lock()
	if !force && time.Since(frontarrMoves.tried) < 10*time.Minute {
		frontarrMoves.Unlock()
		return ""
	}
	frontarrMoves.tried = time.Now()
	frontarrMoves.Unlock()

	hint := ""
	if u, err := url.Parse(home); err == nil {
		hint = u.Hostname()
	}
	if net.ParseIP(hint) == nil {
		hint = ownAddress()
	}
	found := findFrontarr(ctx, hint, func(ctx context.Context, u string) bool {
		return u != home && frontarrLooksQuick(ctx, u) && s.frontarrIsOurs(ctx, u)
	})
	if len(found) == 0 {
		s.log.Warn("Frontarr's home address doesn't answer as Frontarr, and it wasn't found on the network", "home", home)
		return ""
	}
	to := found[0]
	pairing.Lock()
	pairing.url = to
	pairing.Unlock()
	if err := s.saveSettings(ctx, map[string]string{"FRONTARR_URL": to}, nil); err != nil {
		s.log.Warn("keeping Frontarr's new address", "err", err)
	}
	msg := fmt.Sprintf("Frontarr moved: found it at %s", to)
	if home != "" {
		msg = fmt.Sprintf("Frontarr moved from %s to %s; the new address is kept", home, to)
	}
	s.log.Info(msg)
	frontarrMoves.Lock()
	frontarrMoves.last, frontarrMoves.at = msg, time.Now()
	frontarrMoves.Unlock()
	return msg
}

// noteFrontarrMove records an address change Frontarr told about itself.
func (s *Server) noteFrontarrMove(from, to string) {
	msg := fmt.Sprintf("Frontarr gave a new home address: %s (was %s)", to, from)
	if from == "" {
		msg = "Frontarr gave its home address: " + to
	}
	s.log.Info(msg)
	frontarrMoves.Lock()
	frontarrMoves.last, frontarrMoves.at = msg, time.Now()
	frontarrMoves.Unlock()
}

// frontarrMovePart is the last change, for the pairing page.
func frontarrMovePart() string {
	frontarrMoves.Lock()
	defer frontarrMoves.Unlock()
	if frontarrMoves.last == "" {
		return ""
	}
	return `<p class="muted">` + html.EscapeString(frontarrMoves.last) + ` (` + frontarrMoves.at.Format("Jan 2, 15:04") + `).</p>`
}
