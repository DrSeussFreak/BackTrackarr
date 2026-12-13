package web

import "testing"

func TestSetupSavesTheNewArrs(t *testing.T) {
	for kind, want := range map[string][2]string{
		"lidarr": {"LIDARR_URL", "LIDARR_API_KEY"}, "readarr": {"READARR_URL", "READARR_API_KEY"},
		"prowlarr": {"PROWLARR_URL", "PROWLARR_API_KEY"}, "bazarr": {"BAZARR_URL", "BAZARR_API_KEY"},
		"mylar": {"MYLAR_URL", "MYLAR_API_KEY"},
	} {
		u, k, _, ok := appKeys(kind, "http://localhost:1")
		if !ok || u != want[0] || k != want[1] {
			t.Errorf("%s: %s %s %v", kind, u, k, ok)
		}
	}
}
