package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Public image registries: what version is the newest image? Docker only
// says that an image is newer, not which version it holds. That is written in
// the image's own settings, which are read here without downloading it.

// It has its own client: a registry's first answer is always "sign in", which
// the shared one would take for a wrong password and pause.
var registryHTTP = &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
	Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 30 * time.Second, MaxConnsPerHost: 4}}

// registryBase is changed in tests.
var registryBase = func(host string) string { return "https://" + host }

const manifestTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
	"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

// imageConfig is the part of an image's settings that tells its version.
type imageConfig struct {
	Created      time.Time
	Architecture string
	Os           string
	Config       struct {
		Labels map[string]string
		Env    []string
	}
}

// splitImage takes an image's name apart: "postgres:16" is library/postgres
// on Docker Hub, tag 16.
func splitImage(ref string) (host, repo, tag string) {
	ref, _, _ = strings.Cut(ref, "@")
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref, tag = ref[:i], ref[i+1:]
	}
	if tag == "" {
		tag = "latest"
	}
	first, rest, more := strings.Cut(ref, "/")
	if more && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host, repo = first, rest
	} else {
		host, repo = "docker.io", ref
	}
	if host == "docker.io" || host == "index.docker.io" {
		host = "registry-1.docker.io"
		if !strings.Contains(repo, "/") {
			repo = "library/" + repo
		}
	}
	return host, repo, tag
}

// imageBase is an image's short name: "sonarr" for lscr.io/linuxserver/sonarr:latest.
func imageBase(ref string) string {
	_, repo, _ := splitImage(ref)
	return strings.ToLower(repo[strings.LastIndex(repo, "/")+1:])
}

var lsBuild = regexp.MustCompile(`-ls\d+$`)

// version is the version an image says it holds, "" when it doesn't say.
func (c imageConfig) version(ref string) string {
	v := strings.TrimSpace(c.Config.Labels["org.opencontainers.image.version"])
	// Many images inherit this label from the Ubuntu or Alpine they start from.
	if c.Config.Labels["org.opencontainers.image.ref.name"] == "ubuntu" && regexp.MustCompile(`^\d\d\.\d\d$`).MatchString(v) {
		v = ""
	}
	if v == "" {
		name := strings.ToUpper(regexp.MustCompile(`[^a-zA-Z0-9]+`).ReplaceAllString(imageBase(ref), "_"))
		want := []string{name + "_VERSION"}
		if name == "POSTGRES" {
			want = []string{"PG_VERSION"}
		}
		for _, k := range append(want, "APP_VERSION") {
			for _, e := range c.Config.Env {
				if x, ok := strings.CutPrefix(e, k+"="); ok && v == "" {
					v = x
				}
			}
		}
	}
	if v == "latest" || v == "main" || v == "master" || v == "nightly" {
		return ""
	}
	return truncate(lsBuild.ReplaceAllString(strings.TrimPrefix(v, "v"), ""), 40)
}

func (c imageConfig) built() int64 {
	if c.Created.Year() < 2010 { // some builds leave the date out
		return 0
	}
	return c.Created.Unix()
}

// registryImage reads the settings of the image digest under ref's name, for
// the same kind of computer as like.
func registryImage(ctx context.Context, ref, digest string, like imageConfig) (imageConfig, error) {
	var out imageConfig
	host, repo, _ := splitImage(ref)
	base := registryBase(host) + "/v2/" + repo
	token := ""
	get := func(path, accept string, v any) error {
		for try := 0; ; try++ {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
			if err != nil {
				return err
			}
			if accept != "" {
				req.Header.Set("Accept", accept)
			}
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token) // dropped on a redirect to another host
			}
			resp, err := registryHTTP.Do(req)
			if err != nil {
				return err
			}
			b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized && try == 0 && token == "" {
				if token, err = registryToken(ctx, resp.Header.Get("WWW-Authenticate"), repo); err != nil {
					return err
				}
				continue
			}
			if resp.StatusCode != http.StatusOK {
				return fmt.Errorf("%s answered %s", host, resp.Status)
			}
			if err != nil {
				return err
			}
			return json.Unmarshal(b, v)
		}
	}
	type manifest struct {
		Config    struct{ Digest string }
		Manifests []struct {
			Digest   string
			Platform struct{ Architecture, Os string }
		}
	}
	var m manifest
	if err := get("/manifests/"+digest, manifestTypes, &m); err != nil {
		return out, err
	}
	if m.Config.Digest == "" {
		for _, x := range m.Manifests {
			if x.Platform.Architecture == like.Architecture && x.Platform.Os == like.Os {
				if err := get("/manifests/"+x.Digest, manifestTypes, &m); err != nil {
					return out, err
				}
				break
			}
		}
	}
	if m.Config.Digest == "" {
		return out, errors.New("no image for this kind of computer")
	}
	err := get("/blobs/"+m.Config.Digest, "", &out)
	return out, err
}

var challengePart = regexp.MustCompile(`(\w+)="([^"]*)"`)

// registryToken gets the pass a registry hands to anyone for public images.
func registryToken(ctx context.Context, challenge, repo string) (string, error) {
	p := map[string]string{}
	for _, m := range challengePart.FindAllStringSubmatch(challenge, -1) {
		p[m[1]] = m[2]
	}
	u, err := url.Parse(p["realm"])
	if err != nil || u.Host == "" || u.Scheme != "https" && !strings.HasPrefix(registryBase("x"), "http://") {
		return "", errors.New("the registry needs a sign-in")
	}
	q := u.Query()
	if p["service"] != "" {
		q.Set("service", p["service"])
	}
	q.Set("scope", "repository:"+repo+":pull")
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := registryHTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t) != nil {
		return "", errors.New("the registry needs a sign-in")
	}
	return firstNonEmpty(t.Token, t.AccessToken), nil
}
