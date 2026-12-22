package web

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/core"
)

// Two addresses: the public one is what a person opens in a browser, the
// private one is how apps on the same network call in (webhooks). Without a
// private one, the public address is used for both.

func (s *Server) privateURL(r *http.Request) string {
	if s.cfg.PrivateURL != "" {
		return s.cfg.PrivateURL
	}
	return s.baseURL(r)
}

// guessPrivateURL suggests a private address: the one in the browser when the
// site was opened directly, else this machine's own network address and port.
func (s *Server) guessPrivateURL(r *http.Request) string {
	proxied := s.cfg.TrustProxy || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != ""
	if !proxied && r.TLS == nil && r.Host != "" {
		return "http://" + r.Host
	}
	_, port, err := net.SplitHostPort(s.cfg.Listen)
	if err != nil || port == "" {
		port = "8787"
	}
	if ip := ownAddress(); ip != "" {
		return "http://" + net.JoinHostPort(ip, port)
	}
	return ""
}

// ownAddress is this machine's (or container's) first private IPv4 address.
func ownAddress() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		if ip := n.IP.To4(); ip != nil && ip.IsPrivate() {
			return ip.String()
		}
	}
	return ""
}

var addressTestHTTP = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// checkOwnAddress asks an address for this app's health page and confirms
// the answer came from this very copy.
func (s *Server) checkOwnAddress(ctx context.Context, addr string) string {
	u, err := url.Parse(addr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "Start the address with http:// or https://."
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(addr, "/")+"/healthz", nil)
	if err != nil {
		return "That doesn't look like an address."
	}
	resp, err := addressTestHTTP.Do(req)
	if err != nil {
		return "Nothing answered at that address."
	}
	defer resp.Body.Close()
	if resp.Header.Get("X-Backtrackarr-Boot") != s.boot {
		return "Something answered, but it isn't this BackTrackarr."
	}
	return ""
}

func (s *Server) setupAddressTest(w http.ResponseWriter, r *http.Request) {
	addr := strings.TrimRight(strings.TrimSpace(r.FormValue("url")), "/")
	if addr == "" { // the apps send the Setup form's own field
		addr = strings.TrimRight(strings.TrimSpace(r.FormValue("PRIVATE_URL")), "/")
	}
	if addr == "" {
		jsonFail(w, http.StatusBadRequest, "Type an address first.")
		return
	}
	if problem := s.checkOwnAddress(r.Context(), addr); problem != "" {
		jsonFail(w, http.StatusBadRequest, problem)
		return
	}
	writeJSON(w, M{"ok": true, "message": "✓ It answers. Save to use it."})
}

// arrHookRow is one Sonarr or Radarr and the webhook address it should call.
type arrHookRow struct {
	core.ArrHook
	URL string `json:"url"`
}

// arrWebhook takes events from Sonarr, Radarr and Whisparr.
func (s *Server) arrWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.tokenOK(r) {
		http.NotFound(w, r)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "could not read the request", http.StatusBadRequest)
		return
	}
	msg, err := s.eng.ArrEvent(r.Context(), r.PathValue("instance"), raw)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, M{"ok": true, "result": msg})
}

// appWebhook takes a message from any other app: Lidarr, Readarr, Prowlarr,
// Bazarr, Jellyseerr, Tautulli, or anything that can call a webhook.
func (s *Server) appWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.tokenOK(r) {
		http.NotFound(w, r)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "could not read the request", http.StatusBadRequest)
		return
	}
	writeJSON(w, M{"ok": true, "result": s.eng.AppEventAs(r.Context(), r.PathValue("name"), raw, r.Header.Get(core.TautulliActionHeader))})
}

func (s *Server) setupArrHooks(w http.ResponseWriter, r *http.Request) {
	base := s.privateURL(r)
	rows := []arrHookRow{}
	for _, h := range s.eng.ArrHooks(r.Context(), base) {
		rows = append(rows, arrHookRow{h, core.ArrHookURL(base, h.Instance, s.cfg.WebhookToken)})
	}
	if wantsBlocks(r) {
		writeBlocks(w, "Instant updates", arrHookBlocks(rows, base))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, M{"hooks": rows, "address": base})
}

// setupArrHookOn adds the webhook to one instance. That changes the other
// app's settings, so it only runs from the button that says so.
func (s *Server) setupArrHookOn(w http.ResponseWriter, r *http.Request) {
	instance := r.FormValue("instance")
	if err := s.eng.SetArrHook(r.Context(), instance, s.privateURL(r)); err != nil {
		jsonFail(w, http.StatusBadGateway, strings.ToUpper(err.Error()[:1])+err.Error()[1:]+".")
		return
	}
	s.log.Info("arr webhook added from setup", "instance", instance)
	writeJSON(w, M{"ok": true})
}
