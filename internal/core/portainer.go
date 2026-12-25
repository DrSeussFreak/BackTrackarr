package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DrSeussFreak/BackTrackarr/internal/config"
)

// Portainer runs the containers. BackTrackarr reads which ones there are and
// asks it to recreate one with a newer image; nothing else is changed there.

// portainerCertKV is the fingerprint of Portainer's own certificate, once
// someone has pressed Trust. Only that exact certificate is then accepted.
const portainerCertKV = "appupdates|cert"

// ErrOwnCert means Portainer answered with a certificate nobody vouches for.
type ErrOwnCert struct{ Fingerprint string }

func (e *ErrOwnCert) Error() string { return "Portainer uses its own certificate" }

type portainer struct {
	base, key string
	http      *http.Client
}

func newPortainer(base, key, pinned string) *portainer {
	// Its own transport: http.DefaultTransport is wrapped when the app runs.
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 30 * time.Second,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	if pinned != "" {
		// The usual check is replaced by a stricter one: this certificate only.
		tr.TLSClientConfig.InsecureSkipVerify = true
		tr.TLSClientConfig.VerifyConnection = func(cs tls.ConnectionState) error {
			if fp := certFingerprint(cs); fp != pinned {
				return &ErrOwnCert{fp}
			}
			return nil
		}
	}
	return &portainer{base: strings.TrimRight(base, "/"), key: key, http: &http.Client{Transport: tr,
		// A redirect could carry the key to another address.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func certFingerprint(cs tls.ConnectionState) string {
	if len(cs.PeerCertificates) == 0 {
		return ""
	}
	sum := sha256.Sum256(cs.PeerCertificates[0].Raw)
	return hex.EncodeToString(sum[:])
}

// PortainerSet reports whether Portainer's address and key are filled in.
func (e *Engine) PortainerSet() bool {
	return config.Value("PORTAINER_URL") != "" && config.Value("PORTAINER_API_KEY") != ""
}

func (e *Engine) portainer(ctx context.Context) (*portainer, error) {
	if !e.PortainerSet() {
		return nil, errors.New("Portainer isn't connected")
	}
	pin, _ := e.st.GetKV(ctx, portainerCertKV)
	return newPortainer(config.Value("PORTAINER_URL"), config.Value("PORTAINER_API_KEY"), pin), nil
}

// TryPortainer checks an address and access token before they are saved.
func (e *Engine) TryPortainer(ctx context.Context, base, key string) error {
	pin, _ := e.st.GetKV(ctx, portainerCertKV)
	_, _, err := newPortainer(base, key, pin).containers(ctx)
	if err == nil {
		return nil
	}
	var own *ErrOwnCert
	if errors.As(err, &own) {
		return own
	}
	return errors.New(plainPortainerError(err))
}

// plainPortainerError says what went wrong in reaching Portainer.
func plainPortainerError(err error) string {
	var ue *url.Error
	var notJSON *json.SyntaxError
	switch {
	case errors.Is(err, errNotFound), errors.As(err, &notJSON):
		return "that address answered, but it isn't Portainer"
	case errors.As(err, &ue):
		return "nothing answered at Portainer's address. Check the address, its port, and http or https"
	}
	return err.Error()
}

// TrustPortainerCert accepts Portainer's own certificate from now on.
func (e *Engine) TrustPortainerCert(ctx context.Context, fingerprint string) error {
	if b, err := hex.DecodeString(fingerprint); err != nil || len(b) != sha256.Size {
		return errors.New("that isn't a certificate fingerprint")
	}
	return e.st.SetKV(ctx, portainerCertKV, strings.ToLower(fingerprint))
}

func (p *portainer) call(ctx context.Context, wait time.Duration, method, path string, in, out any) error {
	return p.send(ctx, wait, method, path, nil, in, out)
}

// send is call with extra headers. A func(io.Reader) error as out reads the answer as it comes in.
// withHeader also keeps an answer's headers.
type withHeader struct {
	Header http.Header
	out    any
}

func (p *portainer) send(ctx context.Context, wait time.Duration, method, path string, extra map[string]string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", p.key)
	req.Header.Set("Accept", "application/json")
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.http.Do(req)
	if err != nil {
		var own *ErrOwnCert
		if errors.As(err, &own) {
			return own
		}
		var bad *tls.CertificateVerificationError
		if errors.As(err, &bad) && len(bad.UnverifiedCertificates) > 0 {
			sum := sha256.Sum256(bad.UnverifiedCertificates[0].Raw)
			return &ErrOwnCert{hex.EncodeToString(sum[:])}
		}
		return err
	}
	defer resp.Body.Close()
	if h, ok := out.(*withHeader); ok {
		h.Header, out = resp.Header, h.out
	}
	if read, ok := out.(func(io.Reader) error); ok && resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		return read(resp.Body)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("Portainer didn't accept the access token")
	case resp.StatusCode == http.StatusForbidden:
		return errors.New("Portainer says this access token may not do that")
	case resp.StatusCode == http.StatusNotFound:
		return errNotFound
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		var m struct{ Message, Details string }
		_ = json.Unmarshal(b, &m)
		why := strings.TrimSpace(firstNonEmpty(m.Details, m.Message))
		if why == "" {
			why = resp.Status
		}
		return fmt.Errorf("Portainer: %s", truncate(why, 300))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// runningContainer is one container Portainer knows, running or not.
type runningContainer struct {
	Env     int
	EnvName string
	EnvHost string // the server's address, when Portainer has one
	ID      string
	Name    string
	Image   string
	Service string // its name in the stack
	Stack   string
	Swarm   bool
	State   string // "running", "exited"
	Status  string // "Up 3 hours (healthy)"
	Ports   []int
	Network string // "host", "container:<id>" or a network

	StackSlot string // the stack in Portainer it belongs to, "" for none
}

// Ref names a container in the saved settings: ids change with each update.
func (c runningContainer) Ref() string { return strconv.Itoa(c.Env) + "/" + c.Name }

func (c runningContainer) running() bool { return c.State == "running" || c.State == "" }

// portainerServer is one server (Portainer calls it an environment).
type portainerServer struct {
	ID     int
	Name   string
	Agent  string // its agent's version; "" when Portainer reaches Docker directly
	HasOne bool   // reached through an agent
	Docker bool
	Down   bool
}

// containers lists the containers on every Docker server. down names the
// servers that didn't answer.
func (p *portainer) containers(ctx context.Context) (out []runningContainer, down []string, err error) {
	out, servers, err := p.everything(ctx)
	for _, s := range servers {
		if s.Down && s.Docker {
			down = append(down, s.Name)
		}
	}
	return out, down, err
}

func (p *portainer) everything(ctx context.Context) (out []runningContainer, servers []portainerServer, err error) {
	var envs []struct {
		ID        int `json:"Id"`
		Name      string
		Type      int
		Status    int
		URL       string
		PublicURL string
		Agent     struct{ Version string }
	}
	if err := p.call(ctx, 20*time.Second, http.MethodGet, "/api/endpoints?excludeSnapshots=true", nil, &envs); err != nil {
		return nil, nil, err
	}
	for _, v := range envs {
		// 1 Docker, 2 Docker agent, 4 Docker edge agent; 5 to 7 are Kubernetes.
		srv := portainerServer{ID: v.ID, Name: v.Name, Agent: strings.TrimPrefix(v.Agent.Version, "v"), Docker: v.Type == 1 || v.Type == 2 || v.Type == 4,
			HasOne: v.Type == 2 || v.Type == 4 || v.Type == 6 || v.Type == 7, Down: v.Status == 2}
		if !srv.Docker {
			servers = append(servers, srv)
			continue
		}
		var list []struct {
			ID         string `json:"Id"`
			Names      []string
			Image      string
			State      string
			Status     string
			Labels     map[string]string
			Ports      []struct{ PublicPort int }
			HostConfig struct{ NetworkMode string }
		}
		answer := withHeader{out: &list}
		err := p.call(ctx, 30*time.Second, http.MethodGet, dockerPath(v.ID, "containers/json?all=1"), nil, &answer)
		// The agent says which version it is with every answer. Portainer's own
		// note of it is minutes old after an upgrade.
		if is := strings.TrimPrefix(answer.Header.Get("Portainer-Agent"), "v"); err == nil && srv.HasOne && is != "" {
			srv.Agent = is
		}
		srv.Down = err != nil
		servers = append(servers, srv)
		if err != nil {
			continue
		}
		host := hostOf(v.PublicURL)
		if host == "" && !strings.HasPrefix(v.URL, "unix:") && !strings.HasPrefix(v.URL, "npipe:") {
			host = hostOf(v.URL)
		}
		for _, c := range list {
			rc := runningContainer{Env: v.ID, EnvName: v.Name, EnvHost: host, ID: c.ID, Image: c.Image, Service: c.Labels["com.docker.compose.service"],
				Stack: c.Labels["com.docker.compose.project"], Swarm: c.Labels["com.docker.swarm.service.id"] != "", State: c.State, Status: c.Status, Network: c.HostConfig.NetworkMode}
			for _, n := range c.Names {
				if n = strings.TrimPrefix(n, "/"); !strings.Contains(n, "/") {
					rc.Name = n
				}
			}
			for _, pt := range c.Ports {
				if pt.PublicPort > 0 {
					rc.Ports = append(rc.Ports, pt.PublicPort)
				}
			}
			if rc.Name != "" && !isAgent(rc.Image) { // agents are listed with Portainer itself
				out = append(out, rc)
			}
		}
	}
	return out, servers, nil
}

// ownVersion is Portainer's version, and a newer one when it knows of any.
func (p *portainer) ownVersion(ctx context.Context) (now, newer string, err error) {
	var v struct {
		ServerVersion   string
		LatestVersion   string
		UpdateAvailable bool
	}
	err = p.call(ctx, 20*time.Second, http.MethodGet, "/api/system/version", nil, &v)
	if errors.Is(err, errNotFound) { // before 2.19 or so
		var old struct{ Version string }
		err = p.call(ctx, 20*time.Second, http.MethodGet, "/api/status", nil, &old)
		return old.Version, "", err
	}
	if v.UpdateAvailable {
		newer = strings.TrimPrefix(v.LatestVersion, "v")
	}
	return strings.TrimPrefix(v.ServerVersion, "v"), newer, err
}

// olderVersion: is a an older version than b? Unknown ones are not.
func olderVersion(a, b string) bool {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	if a == "" || b == "" {
		return false
	}
	for i := 0; i < len(x) && i < len(y); i++ {
		m, e1 := strconv.Atoi(x[i])
		n, e2 := strconv.Atoi(y[i])
		if e1 != nil || e2 != nil {
			return false
		}
		if m != n {
			return m < n
		}
	}
	return len(x) < len(y)
}

func dockerPath(env int, rest string) string {
	return "/api/endpoints/" + strconv.Itoa(env) + "/docker/" + rest
}

func hostOf(raw string) string {
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "tcp://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// errPinned: the container names one exact image, so there is never a newer one.
var errPinned = errors.New("its image is fixed to one exact build, so there is nothing newer to get")

// imageLook is what a container runs, and what its image's name points to now.
type imageLook struct {
	Ref     string // the image's name, with its tag
	Version string // "" when the image doesn't say
	Built   int64
	Newer   string // the newer image, "" when up to date
	Remove  bool   // it deletes itself when stopped
	like    imageConfig
	have    []string // what the running image is known by
}

// newerImage is the newer image a container could run, "" when it is up to date.
func (p *portainer) newerImage(ctx context.Context, c runningContainer) (string, error) {
	l, err := p.look(ctx, c, p.newest)
	return l.Newer, err
}

func (p *portainer) look(ctx context.Context, c runningContainer, newest func(context.Context, int, string) (string, error)) (imageLook, error) {
	l := imageLook{Ref: c.Image}
	var in struct {
		Image      string
		Config     struct{ Image string }
		HostConfig struct{ AutoRemove bool }
	}
	if err := p.call(ctx, 20*time.Second, http.MethodGet, dockerPath(c.Env, "containers/"+url.PathEscape(c.ID)+"/json"), nil, &in); err != nil {
		if errors.Is(err, errNotFound) {
			err = errors.New("Portainer couldn't show its settings")
		}
		return l, err
	}
	l.Ref, l.Remove = in.Config.Image, in.HostConfig.AutoRemove
	var img struct {
		RepoDigests []string
		imageConfig
	}
	if err := p.call(ctx, 20*time.Second, http.MethodGet, dockerPath(c.Env, "images/"+url.PathEscape(in.Image)+"/json"), nil, &img); err != nil {
		if errors.Is(err, errNotFound) {
			err = errors.New("its image was removed from the server, so it can't be compared")
		}
		return l, err
	}
	l.like, l.Version, l.Built = img.imageConfig, img.version(l.Ref), img.built()
	for _, d := range img.RepoDigests {
		if _, sum, ok := strings.Cut(d, "@"); ok {
			l.have = append(l.have, sum)
		}
	}
	if strings.Contains(l.Ref, "@sha256:") || strings.HasPrefix(l.Ref, "sha256:") || l.Ref == "" {
		return l, errPinned
	}
	if len(img.RepoDigests) == 0 {
		return l, errors.New("its image was made on the server, so there is no newer one to compare with")
	}
	now, err := newest(ctx, c.Env, l.Ref)
	if err != nil {
		return l, err
	}
	for _, d := range img.RepoDigests {
		if strings.HasSuffix(d, "@"+now) {
			return l, nil
		}
	}
	l.Newer = now
	return l, nil
}

// registryID finds the registry in Portainer whose saved sign-in fits ref, 0 when there is none.
func (p *portainer) registryID(ctx context.Context, env int, ref string) (int, error) {
	var l []struct {
		ID             int `json:"Id"`
		Type           int
		URL, Username  string
		Authentication bool
	}
	if err := p.call(ctx, 20*time.Second, http.MethodGet, "/api/endpoints/"+strconv.Itoa(env)+"/registries", nil, &l); err != nil {
		return 0, err
	}
	host, repo, _ := splitImage(ref)
	best, id := 0, 0
	for _, x := range l {
		at := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(x.URL, "https://"), "http://"), "/")
		if !x.Authentication || at == "" {
			continue
		}
		score := 0
		if h, _, _ := strings.Cut(at, "/"); h == "docker.io" || h == "index.docker.io" || h == "registry-1.docker.io" {
			if host != "registry-1.docker.io" {
				continue
			}
			score = 1
		} else if strings.HasPrefix(host+"/"+repo+"/", at+"/") {
			score = len(at)
		} else {
			continue
		}
		// With several sign-ins for one place, the image owner's own is the best guess.
		if x.Username != "" && strings.HasPrefix(strings.ToLower(repo), strings.ToLower(x.Username)+"/") {
			score += 1000
		}
		if score > best {
			best, id = score, x.ID
		}
	}
	return id, nil
}

// newestPrivate is newest for an image not everyone may see. Portainer uses
// its saved sign-ins only to download, never to look, so it downloads the
// newest image. That leaves running containers as they are.
func (p *portainer) newestPrivate(ctx context.Context, env int, ref string) (string, error) {
	host, _, _ := splitImage(ref)
	if host == "registry-1.docker.io" {
		host = "docker.io"
	}
	id, err := p.registryID(ctx, env, ref)
	if err != nil {
		return "", errors.New("its newest image couldn't be looked up")
	}
	if id == 0 {
		return "", errors.New("its image is private, or its registry didn't answer. If it is private, add a sign-in for " + host + " in Portainer, under Registries")
	}
	err = p.pullAs(ctx, env, ref, id)
	switch {
	case err != nil && (usedUp(err) || registryBusy(err)):
		return "", errors.New("its image registry has had too many requests for now. It is asked again at the next check")
	case err != nil:
		return "", errors.New("its image is private, and Portainer's sign-in for " + host + " didn't open it")
	}
	digests, _, err := p.localImage(ctx, env, ref)
	if err != nil || len(digests) == 0 {
		return "", errors.New("its newest image couldn't be looked up")
	}
	return digests[0], nil
}

// localImage reads the image a server holds under ref: its digests and settings.
func (p *portainer) localImage(ctx context.Context, env int, ref string) (digests []string, c imageConfig, err error) {
	var img struct {
		RepoDigests []string
		imageConfig
	}
	if err := p.call(ctx, 20*time.Second, http.MethodGet, dockerPath(env, "images/"+ref+"/json"), nil, &img); err != nil {
		return nil, c, err
	}
	for _, d := range img.RepoDigests {
		if _, sum, ok := strings.Cut(d, "@"); ok {
			digests = append(digests, sum)
		}
	}
	return digests, img.imageConfig, nil
}

// usedUp: a registry's allowance is spent, as Docker Hub's is for some hours.
func usedUp(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "pull rate limit")
}

// registryBusy: the registry turned the request away for a moment. GitHub's
// does this to a few requests in any burst, and is free again at once.
func registryBusy(err error) bool {
	if err == nil || usedUp(err) {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "toomanyrequests") || strings.Contains(s, "too many requests")
}

var busyWaits = []time.Duration{time.Second, 3 * time.Second, 8 * time.Second} // shorter in tests

// whenFree does fn, and again after a short wait while the registry is busy.
func whenFree(ctx context.Context, fn func() error) error {
	err := fn()
	for _, w := range busyWaits {
		if !registryBusy(err) {
			break
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(w + time.Duration(rand.Int64N(int64(w)))): // spread out, so they don't all return together
		}
		err = fn()
	}
	return err
}

// newest asks the image's registry, through the server, what a name points to.
func (p *portainer) newest(ctx context.Context, env int, ref string) (string, error) {
	var dist struct {
		Descriptor struct {
			Digest string `json:"digest"`
		}
	}
	err := whenFree(ctx, func() error {
		return p.call(ctx, 45*time.Second, http.MethodGet, dockerPath(env, "distribution/"+ref+"/json"), nil, &dist)
	})
	switch {
	case err != nil && (usedUp(err) || registryBusy(err)):
		return "", errors.New("its image registry has had too many requests for now. It is asked again at the next check")
	case err != nil:
		return p.newestPrivate(ctx, env, ref)
	}
	if !strings.HasPrefix(dist.Descriptor.Digest, "sha256:") {
		return "", errors.New("its newest image couldn't be looked up")
	}
	return dist.Descriptor.Digest, nil
}

// recreate swaps the container for one from the image the server holds now,
// with the same settings. The image is pulled first, by pull: Portainer's own
// pull here takes a failed download for a good one, and gives up after a minute.
func (p *portainer) recreate(ctx context.Context, c runningContainer) error {
	return p.call(ctx, 20*time.Minute, http.MethodPost, "/api/docker/"+strconv.Itoa(c.Env)+"/containers/"+url.PathEscape(c.ID)+"/recreate", map[string]bool{"PullImage": false}, nil)
}

// start starts a stopped container.
func (p *portainer) start(ctx context.Context, c runningContainer) error {
	return p.call(ctx, time.Minute, http.MethodPost, dockerPath(c.Env, "containers/"+url.PathEscape(c.ID)+"/start"), nil, nil)
}

// pull downloads the newest image for ref to a server, with the sign-in saved
// in Portainer when it has one for that registry. Containers stay as they are.
func (p *portainer) pull(ctx context.Context, env int, ref string) error {
	id, err := p.registryID(ctx, env, ref)
	if err != nil {
		id = 0
	}
	if id != 0 {
		if err = p.pullAs(ctx, env, ref, id); err == nil || usedUp(err) || registryBusy(err) || ctx.Err() != nil {
			return err
		}
		// An old sign-in must not get in the way of a public image.
		if p.pullAs(ctx, env, ref, 0) == nil {
			return nil
		}
		return err
	}
	return p.pullAs(ctx, env, ref, 0)
}

func (p *portainer) pullAs(ctx context.Context, env int, ref string, registry int) error {
	host, repo, tag := splitImage(ref)
	if host == "registry-1.docker.io" {
		host = "docker.io"
	}
	extra := map[string]string{}
	if registry != 0 {
		extra["X-Registry-Auth"] = base64.StdEncoding.EncodeToString([]byte(`{"registryId":` + strconv.Itoa(registry) + `}`))
	}
	q := url.Values{"fromImage": {host + "/" + repo}, "tag": {tag}}
	return whenFree(ctx, func() error {
		return p.send(ctx, 30*time.Minute, http.MethodPost, dockerPath(env, "images/create?"+q.Encode()), extra, nil, func(body io.Reader) error {
			for d := json.NewDecoder(body); ; { // a failed download is told here, after a good status
				var m struct{ Error string }
				switch err := d.Decode(&m); {
				case err == io.EOF:
					return nil
				case err != nil:
					return err
				case m.Error != "":
					return errors.New(m.Error)
				}
			}
		})
	})
}

func (e *Engine) testPortainer(t *connRun, b, k string) {
	pin, _ := e.st.GetKV(t.ctx, portainerCertKV)
	all, down, err := newPortainer(b, k, pin).containers(t.ctx)
	var own *ErrOwnCert
	switch {
	case errors.As(err, &own):
		t.fail("Portainer uses its own certificate", "Save this, then open App updates, check its fingerprint and press Trust it.")
	case errors.Is(err, errNotFound):
		t.fail("That address isn't Portainer", "Use the address you open Portainer at.")
	case err != nil:
		t.fail("Portainer didn't answer as expected", upperFirst(truncate(err.Error(), 200))+".")
	default:
		t.add("%s", plural(len(all), "running container"))
		if len(down) > 0 {
			t.warn("Connected, but Portainer can't reach "+strings.Join(down, ", "), "Check that server in Portainer.")
		}
	}
}
