package web

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/auth"
	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// ---- finding Frontarr on the network, and pairing from this side ----
//
// The admin looks for Frontarr here and chooses Pair. That opens Frontarr
// with a one-time invite; Frontarr's owner (signed in there) starts the usual
// pairing, and the request carrying the invite is allowed by itself, since the
// admin here already chose it. Keys are handed over as before.

// frontarrLooks says whether an address is a Frontarr: its /api/hello, asked
// with nothing, names the app.
func frontarrLooks(ctx context.Context, base string, wait time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/api/hello", nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var hi struct{ App string }
	return resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&hi) == nil && hi.App == "frontarr"
}

// lanGateways are the addresses this machine sends its traffic through: in
// Docker, that is the computer running it.
func lanGateways() (out []string) {
	b, _ := os.ReadFile("/proc/net/route")
	for _, l := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(l)
		if len(f) > 2 && f[1] == "00000000" {
			if v, err := strconv.ParseUint(f[2], 16, 32); err == nil {
				out = append(out, net.IPv4(byte(v), byte(v>>8), byte(v>>16), byte(v>>24)).String())
			}
		}
	}
	return out
}

// frontarrPorts: Frontarr's usual port, and the ports of addresses kept here.
func frontarrPorts() []string {
	ports := []string{"8788"}
	for _, k := range []string{"FRONTARR_URL", "FRONTARR_AWAY_URL"} {
		if u, err := url.Parse(config.Value(k)); err == nil && u.Port() != "" && u.Port() != "8788" && u.Scheme == "http" {
			ports = append(ports, u.Port())
		}
	}
	return ports
}

// scanLAN: tests turn off looking through whole networks.
var scanLAN = true

// findFrontarr looks at the likely places and every address on the small
// private networks it can see (the hint is the address this page was opened
// at, which is on the home network even when this app runs in Docker).
func findFrontarr(ctx context.Context, hint string, looks func(context.Context, string) bool) []string {
	seen, try := map[string]bool{}, []string{}
	ports := frontarrPorts()
	add := func(host string) {
		if host == "" {
			return
		}
		for _, p := range ports {
			u := "http://" + net.JoinHostPort(host, p)
			if !seen[u] {
				seen[u] = true
				try = append(try, u)
			}
		}
	}
	var nets []*net.IPNet
	small := func(ip net.IP) {
		if ip = ip.To4(); ip != nil && ip.IsPrivate() {
			nets = append(nets, &net.IPNet{IP: ip.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)})
		}
	}
	if ip := net.ParseIP(hint); ip != nil {
		add(hint)
		small(ip)
	}
	for _, k := range []string{"FRONTARR_URL", "FRONTARR_AWAY_URL"} {
		if u, err := url.Parse(config.Value(k)); err == nil && u.Hostname() != "" {
			add(u.Hostname())
			if ip := net.ParseIP(u.Hostname()); ip != nil {
				small(ip)
			}
		}
	}
	for _, g := range lanGateways() {
		add(g)
	}
	add("host.docker.internal")
	add("frontarr")
	add("127.0.0.1")
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, ad := range addrs {
			if n, ok := ad.(*net.IPNet); ok && !n.IP.IsLoopback() {
				small(n.IP)
			}
		}
	}
	if !scanLAN {
		nets = nil
	}
	for _, n := range nets {
		base := n.IP.To4()
		for i := 1; i < 255; i++ {
			add(net.IPv4(base[0], base[1], base[2], byte(i)).String())
		}
	}
	found := make([]bool, len(try))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 128)
	for i, u := range try {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			found[i] = looks(ctx, u)
		}()
	}
	wg.Wait()
	var out []string
	for i, u := range try {
		if found[i] {
			out = append(out, u)
		}
	}
	return out
}

func frontarrLooksQuick(ctx context.Context, u string) bool {
	return frontarrLooks(ctx, u, 800*time.Millisecond)
}

var frontarrInvites = struct {
	sync.Mutex
	m map[string]time.Time
}{m: map[string]time.Time{}}

// takeInvite uses up a live invite; each works once, for 10 minutes.
func takeInvite(code string) bool {
	frontarrInvites.Lock()
	defer frontarrInvites.Unlock()
	at, ok := frontarrInvites.m[code]
	delete(frontarrInvites.m, code)
	return ok && code != "" && time.Since(at) < 10*time.Minute
}

// frontarrInvite opens the chosen Frontarr with a one-time invite.
func (s *Server) frontarrInvite(w http.ResponseWriter, r *http.Request) {
	addr := strings.TrimRight(strings.TrimSpace(r.FormValue("url")), "/")
	if addr != "" && !strings.Contains(addr, "://") {
		addr = "http://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !frontarrLooks(r.Context(), addr, 5*time.Second) {
		s.flash(w, r, "/frontarr/pair", "No Frontarr answers at "+addr+".")
		return
	}
	self := s.cfg.PrivateURL
	if self == "" {
		self = s.guessPrivateURL(r)
	}
	if self == "" {
		s.flash(w, r, "/frontarr/pair", "This app's own address isn't known. Set the private address in Settings.")
		return
	}
	code := auth.Token(16)
	frontarrInvites.Lock()
	for c, at := range frontarrInvites.m {
		if time.Since(at) > 10*time.Minute {
			delete(frontarrInvites.m, c)
		}
	}
	frontarrInvites.m[code] = time.Now()
	frontarrInvites.Unlock()
	http.Redirect(w, r, addr+"/#/arr/pairbt/"+url.PathEscape(strings.TrimRight(self, "/"))+"/"+code, http.StatusSeeOther)
}
