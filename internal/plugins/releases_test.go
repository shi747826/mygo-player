package plugins

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestListPlayerAndPluginReleases(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/player/releases":
			_ = json.NewEncoder(w).Encode([]githubReleaseListItem{
				{
					TagName:     "v0.3.26",
					PublishedAt: "2026-12-12T01:00:00Z",
					Assets: []githubAsset{
						{Name: "mygo-player-0.3.26-macos-arm64.zip", Size: 100},
						{Name: "mygo-player-0.3.26-windows-amd64-setup.exe", Size: 200},
					},
				},
				{
					TagName:     "v0.3.25",
					PublishedAt: "2026-12-10T01:00:00Z",
					Assets: []githubAsset{
						{Name: "mygo-player-0.3.25-macos-arm64.zip", Size: 100},
					},
				},
				{
					TagName: "v0.3.24-draft",
					Draft:   true,
					Assets:  []githubAsset{{Name: "mygo-player-0.3.24-macos-arm64.zip", Size: 100}},
				},
			})
		case "/repos/example/source/releases":
			_ = json.NewEncoder(w).Encode([]githubReleaseListItem{
				{
					TagName:     "v0.3.8",
					PublishedAt: "2026-12-12T01:00:00Z",
					Assets:      []githubAsset{{Name: "source-darwin-arm64.zip", Size: 50}},
				},
				{
					TagName:     "v0.3.7",
					PublishedAt: "2026-12-05T01:00:00Z",
					Assets:      []githubAsset{{Name: "source-darwin-arm64.zip", Size: 50}},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	g := githubInstaller{
		client:     srv.Client(),
		apiBase:    srv.URL,
		credential: func(context.Context) string { return "" },
		goos:       "darwin",
		goarch:     "arm64",
	}

	playerRels, err := g.listPlayerReleases(context.Background(), "https://github.com/example/player", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(playerRels) != 2 || playerRels[0].Version != "0.3.26" || !playerRels[0].IsLatest || playerRels[1].Version != "0.3.25" || playerRels[1].IsLatest {
		t.Fatalf("unexpected player releases: %+v", playerRels)
	}

	pluginRels, err := g.listPluginReleases(context.Background(), "https://github.com/example/source", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pluginRels) != 2 || pluginRels[0].Tag != "v0.3.8" || pluginRels[1].Tag != "v0.3.7" {
		t.Fatalf("unexpected plugin releases: %+v", pluginRels)
	}
}

func TestProbeLatestPlayerVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead && r.URL.Path == "/example/player/releases/latest" {
			w.Header().Set("Location", "https://github.com/example/player/releases/tag/v0.3.33")
			w.WriteHeader(http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	g := githubInstaller{
		client:  srv.Client(),
		apiBase: srv.URL,
	}
	ver, err := g.probeLatestVersion(context.Background(), "https://github.com/example/player")
	if err != nil {
		t.Fatal(err)
	}
	if ver != "0.3.33" {
		t.Fatalf("got version %q, want 0.3.33", ver)
	}
}
