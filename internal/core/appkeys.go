package core

import (
	"encoding/json"
	"encoding/xml"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Apps don't hand out their API keys, but each keeps its key in its own
// config file. If those config folders are mounted into this container
// read-only (by default at /configs), Setup can read the keys from there, so
// connecting an app is one click instead of a copy and paste. Nothing is
// written, and the keys are only ever sent to the app they belong to.

// FoundKey is an API key read from an app's config file.
type FoundKey struct {
	Kind string // sonarr, radarr, whisparr, seerr, tautulli
	Port int    // the port that app listens on, 0 when the file doesn't say
	Key  string
	From string // the file, relative to the folder searched, for display
}

const (
	keyScanDepth = 4
	keyScanFiles = 20000
	keyFileMax   = 2 << 20
)

func arrKindIn(s string) string {
	s = strings.ToLower(s)
	for _, k := range []string{"sonarr", "radarr", "whisparr", "lidarr", "readarr", "prowlarr"} {
		if strings.Contains(s, k) {
			return k
		}
	}
	return ""
}

func readSmall(path string) []byte {
	info, err := os.Stat(path)
	if err != nil || info.Size() > keyFileMax || !info.Mode().IsRegular() {
		return nil
	}
	b, _ := os.ReadFile(path)
	return b
}

// ScanConfigKeys looks under root for the config files of apps it knows, and
// returns the keys it finds. A missing or unreadable folder finds nothing.
func ScanConfigKeys(root string) []FoundKey {
	if root == "" {
		return nil
	}
	var out []FoundKey
	seen := 0
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if rel != "." && strings.Count(rel, string(filepath.Separator)) >= keyScanDepth {
				return fs.SkipDir
			}
			return nil
		}
		if seen++; seen > keyScanFiles {
			return fs.SkipAll
		}
		lower := strings.ToLower(rel)
		switch strings.ToLower(d.Name()) {
		case "config.xml": // Sonarr, Radarr, Whisparr (and others that are skipped)
			var c struct {
				Key      string `xml:"ApiKey"`
				Port     int    `xml:"Port"`
				Instance string `xml:"InstanceName"`
			}
			if xml.Unmarshal(readSmall(path), &c) != nil || c.Key == "" {
				return nil
			}
			kind := arrKindIn(c.Instance)
			if kind == "" {
				kind = arrKindIn(filepath.Dir(lower))
			}
			if kind != "" {
				out = append(out, FoundKey{kind, c.Port, c.Key, rel})
			}
		case "config.yaml": // Bazarr
			if !strings.Contains(lower, "bazarr") {
				return nil
			}
			if k := bazarrYAMLKey(readSmall(path)); k.Key != "" {
				k.From = rel
				out = append(out, k)
			}
		case "settings.json": // Jellyseerr, Overseerr
			if !strings.Contains(lower, "seerr") {
				return nil
			}
			var c struct {
				Main struct {
					Key string `json:"apiKey"`
				} `json:"main"`
			}
			if json.Unmarshal(readSmall(path), &c) == nil && c.Main.Key != "" {
				out = append(out, FoundKey{"seerr", 5055, c.Main.Key, rel})
			}
		case "config.ini": // Tautulli, Mylar3, older Bazarr
			kind := ""
			for _, c := range []string{"tautulli", "mylar", "bazarr"} {
				if strings.Contains(lower, c) {
					kind = c
				}
			}
			if kind == "" {
				return nil
			}
			k := FoundKey{Kind: kind, From: rel}
			for _, line := range strings.Split(string(readSmall(path)), "\n") {
				name, val, ok := strings.Cut(line, "=")
				if !ok {
					continue
				}
				val = strings.Trim(strings.TrimSpace(val), `"'`)
				switch strings.TrimSpace(name) {
				case "api_key", "apikey":
					k.Key = val
				case "http_port", "port":
					k.Port, _ = strconv.Atoi(val)
				}
			}
			if k.Key != "" {
				out = append(out, k)
			}
		}
		return nil
	})
	return out
}

// KeyFor picks the key for an app of this kind on this port. With one
// candidate of the kind it is used whatever the port, since containers often
// publish a different port than the app listens on.
func KeyFor(keys []FoundKey, kind string, port int) (FoundKey, bool) {
	var same []FoundKey
	for _, k := range keys {
		if k.Kind != kind {
			continue
		}
		if port != 0 && k.Port == port {
			return k, true
		}
		same = append(same, k)
	}
	if len(same) == 1 {
		return same[0], true
	}
	return FoundKey{}, false
}

// bazarrYAMLKey reads auth.apikey and general.port from Bazarr's
// config.yaml without a YAML library: both are plain "key: value" lines
// one level under their section.
func bazarrYAMLKey(raw []byte) FoundKey {
	k := FoundKey{Kind: "bazarr"}
	section := ""
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") {
			section = strings.TrimSuffix(strings.TrimSpace(line), ":")
			continue
		}
		name, val, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		switch {
		case section == "auth" && name == "apikey":
			k.Key = val
		case section == "general" && name == "port":
			k.Port, _ = strconv.Atoi(val)
		}
	}
	return k
}
