package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	var ue *url.Error
	var notJSON *json.SyntaxError
	switch {
	case errors.Is(err, errNotFound), errors.As(err, &notJSON):
		return errors.New("that address answered, but it isn't Portainer")
	case errors.As(err, &ue):
		return errors.New("nothing answered at " + base + ". Check the address, its port, and http or https")
	}
	return err
}

// TrustPortainerCert accepts Portainer's own certificate from now on.
func (e *Engine) TrustPortainerCert(ctx context.Context, fingerprint string) error {
	if b, err := hex.DecodeString(fingerprint); err != nil || len(b) != sha256.Size {
		return errors.New("that isn't a certificate fingerprint")
	}
	return e.st.SetKV(ctx, portainerCertKV, strings.ToLower(fingerprint))
}

func (p *portainer) call(ctx context.Context, wait time.Duration, method, path string, in, out any) error {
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

// runningContainer is one container Portainer knows.
type runningContainer struct {
	Env     int
	EnvName string
	EnvHost string // the server's address, when Portainer has one
	ID      string
	Name    string
	Image   string
	Service string // its name in the stack
	Ports   []int
	Network string // "host", "container:<id>" or a network
}

// Ref names a container in the saved settings: ids change with each update.
func (c runningContainer) Ref() string { return strconv.Itoa(c.Env) + "/" + c.Name }

// containers lists the running containers on every Docker server. down names
// the servers that didn't answer.
func (p *portainer) containers(ctx context.Context) (out []runningContainer, down []string, err error) {
	var envs []struct {
		ID        int `json:"Id"`
		Name      string
		Type      int
		URL       string
		PublicURL string
	}
	if err := p.call(ctx, 20*time.Second, http.MethodGet, "/api/endpoints?excludeSnapshots=true", nil, &envs); err != nil {
		return nil, nil, err
	}
	for _, v := range envs {
		if v.Type != 1 && v.Type != 2 && v.Type != 4 { // the others are Kubernetes and Azure
			continue
		}
		var list []struct {
			ID         string `json:"Id"`
			Names      []string
			Image      string
			Labels     map[string]string
			Ports      []struct{ PublicPort int }
			HostConfig struct{ NetworkMode string }
		}
		if err := p.call(ctx, 30*time.Second, http.MethodGet, dockerPath(v.ID, "containers/json"), nil, &list); err != nil {
			down = append(down, v.Name)
			continue
		}
		host := hostOf(v.PublicURL)
		if host == "" && !strings.HasPrefix(v.URL, "unix:") && !strings.HasPrefix(v.URL, "npipe:") {
			host = hostOf(v.URL)
		}
		for _, c := range list {
			rc := runningContainer{Env: v.ID, EnvName: v.Name, EnvHost: host, ID: c.ID, Image: c.Image, Service: c.Labels["com.docker.compose.service"], Network: c.HostConfig.NetworkMode}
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
			if rc.Name != "" {
				out = append(out, rc)
			}
		}
	}
	return out, down, nil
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
var errPinned = errors.New("its image is fixed to one exact version, so there is nothing newer to get")

// newerImage compares the image a container runs with the one its name points
// to now. digest is the newer image, "" when the container is up to date.
func (p *portainer) newerImage(ctx context.Context, c runningContainer) (digest string, err error) {
	var in struct {
		Image  string
		Config struct{ Image string }
	}
	if err := p.call(ctx, 20*time.Second, http.MethodGet, dockerPath(c.Env, "containers/"+url.PathEscape(c.ID)+"/json"), nil, &in); err != nil {
		return "", err
	}
	ref := in.Config.Image
	if strings.Contains(ref, "@sha256:") || strings.HasPrefix(ref, "sha256:") || ref == "" {
		return "", errPinned
	}
	var img struct{ RepoDigests []string }
	if err := p.call(ctx, 20*time.Second, http.MethodGet, dockerPath(c.Env, "images/"+url.PathEscape(in.Image)+"/json"), nil, &img); err != nil {
		return "", err
	}
	if len(img.RepoDigests) == 0 {
		return "", errors.New("its image was made on the server, so there is no newer one to compare with")
	}
	var dist struct {
		Descriptor struct {
			Digest string `json:"digest"`
		}
	}
	if err := p.call(ctx, 45*time.Second, http.MethodGet, dockerPath(c.Env, "distribution/"+ref+"/json"), nil, &dist); err != nil {
		return "", fmt.Errorf("couldn't look up its newest image: %w", err)
	}
	now := dist.Descriptor.Digest
	if !strings.HasPrefix(now, "sha256:") {
		return "", errors.New("couldn't look up its newest image")
	}
	for _, d := range img.RepoDigests {
		if strings.HasSuffix(d, "@"+now) {
			return "", nil
		}
	}
	return now, nil
}

// recreate pulls the image and swaps the container for one that uses it, with
// the same settings. Portainer puts the old one back if the new one won't start.
func (p *portainer) recreate(ctx context.Context, c runningContainer) error {
	return p.call(ctx, 20*time.Minute, http.MethodPost, "/api/docker/"+strconv.Itoa(c.Env)+"/containers/"+url.PathEscape(c.ID)+"/recreate", map[string]bool{"PullImage": true}, nil)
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
