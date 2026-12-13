package core

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScanConfigKeys(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("sonarr/config.xml", `<Config><Port>8989</Port><ApiKey>sonarr-key</ApiKey><InstanceName>Sonarr</InstanceName></Config>`)
	write("radarr/config.xml", `<Config><Port>7878</Port><ApiKey>radarr-key</ApiKey></Config>`) // no name: the folder says what it is
	write("radarr4k/config.xml", `<Config><Port>7879</Port><ApiKey>radarr4k-key</ApiKey><InstanceName>Radarr 4K</InstanceName></Config>`)
	write("prowlarr/config.xml", `<Config><Port>9696</Port><ApiKey>prowlarr-key</ApiKey><InstanceName>Prowlarr</InstanceName></Config>`)
	write("jellyseerr/settings.json", `{"main":{"apiKey":"seerr-key"}}`)
	write("tautulli/config.ini", "[General]\nhttp_port = 8181\napi_key = \"tautulli-key\"\n")
	write("other/settings.json", `{"main":{"apiKey":"not-seerr"}}`)
	write("bazarr/config/config.yaml", "general:\n  port: 6767\n  ip: 0.0.0.0\nauth:\n  apikey: bazarr-key\n  type: null\n")
	write("mylar3/config.ini", "[Interface]\nhttp_port = 8090\n[API]\napi_enabled = True\napi_key = mylar-key\n")
	write("sonarr/a/b/c/d/config.xml", `<Config><ApiKey>too-deep</ApiKey><InstanceName>Sonarr</InstanceName></Config>`)
	write("broken/sonarr/config.xml", `not xml at all`)

	keys := ScanConfigKeys(root)
	got := map[string]string{}
	for _, k := range keys {
		got[k.From] = k.Kind + ":" + k.Key
	}
	want := map[string]string{"sonarr/config.xml": "sonarr:sonarr-key", "radarr/config.xml": "radarr:radarr-key", "radarr4k/config.xml": "radarr:radarr4k-key",
		"jellyseerr/settings.json": "seerr:seerr-key", "tautulli/config.ini": "tautulli:tautulli-key", "prowlarr/config.xml": "prowlarr:prowlarr-key",
		"bazarr/config/config.yaml": "bazarr:bazarr-key", "mylar3/config.ini": "mylar:mylar-key"}
	if len(got) != len(want) {
		t.Fatalf("found %v", got)
	}
	for from, v := range want {
		if got[from] != v {
			t.Errorf("%s: got %q, want %q", from, got[from], v)
		}
	}
	// Two Radarrs: the port picks the right one, and an unknown port picks neither.
	if k, ok := KeyFor(keys, "radarr", 7879); !ok || k.Key != "radarr4k-key" {
		t.Fatalf("radarr on 7879: %+v %v", k, ok)
	}
	if _, ok := KeyFor(keys, "radarr", 9999); ok {
		t.Fatal("with two candidates and no matching port, don't guess")
	}
	// One Sonarr: used even when the published port differs.
	if k, ok := KeyFor(keys, "sonarr", 18989); !ok || k.Key != "sonarr-key" {
		t.Fatalf("the only sonarr: %+v %v", k, ok)
	}
	if _, ok := KeyFor(keys, "jellyfin", 8096); ok {
		t.Fatal("no key was found for jellyfin")
	}
	if ScanConfigKeys(filepath.Join(root, "missing")) != nil || ScanConfigKeys("") != nil {
		t.Fatal("a missing folder finds nothing")
	}
}
