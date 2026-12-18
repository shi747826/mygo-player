package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"mygo-player/internal/catalog"
	"mygo-player/internal/plugins"
)

func TestLibraryItemsSorted(t *testing.T) {
	t1 := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

	lib := catalog.Library{
		Favorites: map[string]catalog.Series{
			"legacy-b": {ID: "legacy-b", Title: "B旧藏"},
			"legacy-a": {ID: "legacy-a", Title: "A旧藏"},
			"old":      {ID: "old", Title: "C较早", AddedAt: t1},
			"mid":      {ID: "mid", Title: "A中间", AddedAt: t2},
			"new":      {ID: "new", Title: "Z最新", AddedAt: t3},
		},
		History: map[string]catalog.Progress{
			"h1": {Series: catalog.Series{ID: "h1", Title: "都市风云"}, UpdatedAt: t1},
			"h2": {Series: catalog.Series{ID: "h2", Title: "都市逆袭"}, UpdatedAt: t3},
			"h3": {Series: catalog.Series{ID: "h3", Title: "古装奇缘"}, UpdatedAt: t2},
		},
	}

	recent := libraryItemsSorted(lib, "收藏", "", "recent")
	gotRecent := make([]string, len(recent))
	for i, s := range recent {
		gotRecent[i] = s.ID
	}
	wantRecent := []string{"new", "mid", "old", "legacy-a", "legacy-b"}
	if !reflect.DeepEqual(gotRecent, wantRecent) {
		t.Fatalf("recent sort = %v, want %v", gotRecent, wantRecent)
	}

	byTitle := libraryItemsSorted(lib, "收藏", "", "title")
	gotTitle := make([]string, len(byTitle))
	for i, s := range byTitle {
		gotTitle[i] = s.ID
	}
	wantTitle := []string{"mid", "legacy-a", "legacy-b", "old", "new"}
	if !reflect.DeepEqual(gotTitle, wantTitle) {
		t.Fatalf("title sort = %v, want %v", gotTitle, wantTitle)
	}

	filteredFav := libraryItemsSorted(lib, "收藏", "旧藏", "recent")
	if len(filteredFav) != 2 || filteredFav[0].ID != "legacy-a" || filteredFav[1].ID != "legacy-b" {
		t.Fatalf("filtered favorites = %+v", filteredFav)
	}

	hist := libraryItemsSorted(lib, "历史", "都市", "recent")
	if len(hist) != 2 || hist[0].ID != "h2" || hist[1].ID != "h1" {
		t.Fatalf("filtered history = %+v, want [h2 h1]", hist)
	}
}

func TestProxyFunc(t *testing.T) {
	t.Cleanup(func() {
		plugins.SetManualProxy("")
	})
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9001")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9001")
	t.Setenv("http_proxy", "http://127.0.0.1:9001")
	t.Setenv("https_proxy", "http://127.0.0.1:9001")
	t.Setenv("NO_PROXY", "noproxy.example.com")
	t.Setenv("no_proxy", "noproxy.example.com")

	if got := plugins.SetManualProxy("http://127.0.0.1:7890"); got != "http://127.0.0.1:7890" {
		t.Fatalf("SetManualProxy normalized = %q", got)
	}

	// Loopback and unspecified hosts must always bypass proxy even when manual proxy is set.
	for _, rawURL := range []string{
		"http://localhost:8080/video.m3u8",
		"http://127.0.0.1:18080/seg.ts",
		"http://[::1]:18080/seg.ts",
		"http://0.0.0.0:18080/seg.ts",
	} {
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		u, err := plugins.ProxyFunc(req)
		if err != nil {
			t.Fatalf("ProxyFunc(%s) err = %v", rawURL, err)
		}
		if u != nil {
			t.Fatalf("ProxyFunc(%s) = %v, want nil (loopback bypass)", rawURL, u)
		}
	}

	// External URL must prefer manual proxy over env proxy.
	extReq, _ := http.NewRequest(http.MethodGet, "https://api.example.com/v1", nil)
	u, err := plugins.ProxyFunc(extReq)
	if err != nil {
		t.Fatalf("ProxyFunc external err = %v", err)
	}
	if u == nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("ProxyFunc external = %v, want http://127.0.0.1:7890", u)
	}

	// NO_PROXY still applies to manual proxy.
	noProxyReq, _ := http.NewRequest(http.MethodGet, "https://noproxy.example.com/v1", nil)
	u, err = plugins.ProxyFunc(noProxyReq)
	if err != nil {
		t.Fatalf("ProxyFunc NO_PROXY err = %v", err)
	}
	if u != nil {
		t.Fatalf("ProxyFunc NO_PROXY = %v, want nil", u)
	}

	// Clearing manual proxy falls back to env proxy.
	plugins.SetManualProxy("")
	u, err = plugins.ProxyFunc(extReq)
	if err != nil {
		t.Fatalf("ProxyFunc env fallback err = %v", err)
	}
	if u == nil || u.String() != "http://127.0.0.1:9001" {
		t.Fatalf("ProxyFunc env fallback = %v, want http://127.0.0.1:9001", u)
	}
}

func TestEpisodeSegments(t *testing.T) {
	if got := episodeSegmentRanges(0); got != nil {
		t.Fatalf("episodeSegmentRanges(0) = %v, want nil", got)
	}
	want15 := [][2]int{{0, 15}}
	if got := episodeSegmentRanges(15); !reflect.DeepEqual(got, want15) {
		t.Fatalf("episodeSegmentRanges(15) = %v, want %v", got, want15)
	}
	want30 := [][2]int{{0, 30}}
	if got := episodeSegmentRanges(30); !reflect.DeepEqual(got, want30) {
		t.Fatalf("episodeSegmentRanges(30) = %v, want %v", got, want30)
	}
	want75 := [][2]int{{0, 30}, {30, 60}, {60, 75}}
	if got := episodeSegmentRanges(75); !reflect.DeepEqual(got, want75) {
		t.Fatalf("episodeSegmentRanges(75) = %v, want %v", got, want75)
	}

	eps := make([]catalog.Episode, 75)
	for i := range eps {
		eps[i] = catalog.Episode{ID: fmt.Sprintf("ep-%d", i+1), Number: i + 1}
	}

	client, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(client, nil)
	defer a.cancel()

	// No playing or history -> segment 0.
	if seg := a.defaultEpisodeSegment("s1", eps); seg != 0 {
		t.Fatalf("default segment without history = %d, want 0", seg)
	}

	// History in segment 1 (episode 45, index 44) -> segment 1.
	a.library.History = map[string]catalog.Progress{
		"s1": {Series: catalog.Series{ID: "s1"}, Episode: catalog.Episode{ID: "ep-45", Number: 45}},
	}
	if seg := a.defaultEpisodeSegment("s1", eps); seg != 1 {
		t.Fatalf("default segment from history = %d, want 1", seg)
	}

	// Playing episode in segment 2 (episode 65, index 64) takes precedence over history.
	a.playingSeries = catalog.Series{ID: "s1"}
	a.playingEpisode = catalog.Episode{ID: "ep-65", Number: 65}
	if seg := a.defaultEpisodeSegment("s1", eps); seg != 2 {
		t.Fatalf("default segment from playing episode = %d, want 2", seg)
	}

	// Short list (<=30) always returns 0.
	if seg := a.defaultEpisodeSegment("s1", eps[:25]); seg != 0 {
		t.Fatalf("default segment for <=30 eps = %d, want 0", seg)
	}
}

func TestSearchHistory(t *testing.T) {
	client, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(client, nil)
	defer a.cancel()

	// Blank queries are ignored.
	a.recordSearchHistory("   ")
	if len(a.searchHistory) != 0 {
		t.Fatalf("blank query recorded: %v", a.searchHistory)
	}

	// Deduplication and case-insensitive move-to-front.
	a.recordSearchHistory("Alpha")
	a.recordSearchHistory("Beta")
	a.recordSearchHistory("  alpha ")
	want := []string{"alpha", "Beta"}
	if !reflect.DeepEqual(a.searchHistory, want) {
		t.Fatalf("searchHistory = %v, want %v", a.searchHistory, want)
	}

	// 15-item cap keeps the most recent 15 entries.
	for i := 1; i <= 20; i++ {
		a.recordSearchHistory(fmt.Sprintf("query-%02d", i))
	}
	if len(a.searchHistory) != 15 {
		t.Fatalf("searchHistory len = %d, want 15", len(a.searchHistory))
	}
	if a.searchHistory[0] != "query-20" || a.searchHistory[14] != "query-06" {
		t.Fatalf("unexpected cap bounds: first=%q last=%q", a.searchHistory[0], a.searchHistory[14])
	}

	// Clear resets searchHistory.
	a.clearSearchHistory()
	if len(a.searchHistory) != 0 {
		t.Fatalf("clearSearchHistory left %v", a.searchHistory)
	}
}

func TestToast(t *testing.T) {
	client, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(client, nil)
	defer a.cancel()

	if _, _, ok := a.activeToast(); ok {
		t.Fatal("expected no active toast initially")
	}

	// Blank message is ignored.
	a.showToast("   ")
	if _, _, ok := a.activeToast(); ok {
		t.Fatal("blank toast should be ignored")
	}

	// Standard toast lifecycle.
	a.showToast("已复制到剪贴板")
	msg, isErr, ok := a.activeToast()
	if !ok || isErr || msg != "已复制到剪贴板" {
		t.Fatalf("activeToast = (%q, %v, %v), want (已复制到剪贴板, false, true)", msg, isErr, ok)
	}

	// Error toast replaces active toast and renders via toastOverlay.
	a.showErrorToast("清理缓存失败")
	msg, isErr, ok = a.activeToast()
	if !ok || !isErr || msg != "清理缓存失败" {
		t.Fatalf("activeToast error = (%q, %v, %v), want (清理缓存失败, true, true)", msg, isErr, ok)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Box(c).Fill().Children(func() {
			a.toastOverlay(c)
		})
	}, 900, 620)
	if !tt.HasText("清理缓存失败") {
		t.Fatal("toastOverlay did not render active toast message")
	}

	// Auto-dismiss expiration.
	a.showToastWithDuration("短暂提示", false, 35*time.Millisecond)
	if msg, _, ok := a.activeToast(); !ok || msg != "短暂提示" {
		t.Fatalf("short toast not active: (%q, %v)", msg, ok)
	}
	time.Sleep(80 * time.Millisecond)
	if msg, _, ok := a.activeToast(); ok {
		t.Fatalf("toast did not expire: (%q, %v)", msg, ok)
	}
}

func TestClearTempCache(t *testing.T) {
	dataDir := t.TempDir()

	write := func(rel string, data []byte) string {
		t.Helper()
		full := filepath.Join(dataDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}

	// Temporary cache files that should be removed.
	cacheA := write(filepath.Join("cache", "thumb.bin"), make([]byte, 120))
	cacheB := write(filepath.Join("cache", "nested", "seg.bin"), make([]byte, 280))
	tmpA := write(filepath.Join("plugins", "download.tmp"), make([]byte, 64))
	tmpB := write(filepath.Join("plugins", "demo", "part.TMP"), make([]byte, 36))

	// Cover temp dir in os.TempDir().
	coverDir, err := os.MkdirTemp("", "hgcover-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(coverDir)
	if err := os.WriteFile(filepath.Join(coverDir, "cover.jpg"), make([]byte, 50), 0o644); err != nil {
		t.Fatal(err)
	}

	// Protected user data that must NEVER be touched.
	keepFiles := []string{
		write("library.json", []byte(`{"favorites":{}}`)),
		write("preferences.json", []byte(`{"volume":0.8}`)),
		write(filepath.Join("libraries", "src1", "library.json"), []byte(`{"history":{}}`)),
		write(filepath.Join("plugin-data", "src1", "state.json"), []byte(`{"token":"ok"}`)),
		write(filepath.Join("plugins", "enabled.json"), []byte(`["src1"]`)),
	}

	count, totalBytes := tempCacheSummary(dataDir)
	if count < 5 || totalBytes < 550 {
		t.Fatalf("tempCacheSummary = (%d, %d), want at least (5, 550)", count, totalBytes)
	}

	removed, freed, err := clearTempCache(dataDir)
	if err != nil {
		t.Fatalf("clearTempCache err = %v", err)
	}
	if removed < 5 || freed < 550 {
		t.Fatalf("clearTempCache = (%d, %d), want at least (5, 550)", removed, freed)
	}

	for _, gone := range []string{cacheA, cacheB, tmpA, tmpB, coverDir} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected temp artifact %s to be removed, stat err = %v", gone, err)
		}
	}
	for _, keep := range keepFiles {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("protected file %s was damaged or removed: %v", keep, err)
		}
	}
}

func TestEscClosesUpdateModal(t *testing.T) {
	a := navigationTestApp(t)
	a.showPlayer = true
	a.fullscreenVideo = true
	a.playerUpdate.showRestartDialog = true

	tt := ui.NewTester(a.view, 1280, 820)
	tt.Key(0, ui.KeyEscape)

	if a.playerUpdate.showRestartDialog {
		t.Fatal("Esc did not close playerUpdate.showRestartDialog")
	}
	if !a.fullscreenVideo || !a.showPlayer {
		t.Fatal("Esc should only close the restart dialog before exiting fullscreen/player")
	}

	// Second Esc closes errMessage before fullscreen when errMessage is set.
	a.playerUpdate.errMessage = "更新下载失败"
	tt.Key(0, ui.KeyEscape)
	if a.playerUpdate.errMessage != "" {
		t.Fatal("Esc did not clear playerUpdate.errMessage")
	}
	if !a.fullscreenVideo || !a.showPlayer {
		t.Fatal("Esc should clear update error modal before exiting fullscreen")
	}
}

func TestSpaceIgnoredOutsidePlayer(t *testing.T) {
	a := navigationTestApp(t)
	a.showPlayer = false
	a.page = "收藏"

	tt := ui.NewTester(a.view, 1280, 820)
	tt.Key(0, ui.KeySpace)

	if a.showPlayer {
		t.Fatal("Space outside player should not open player")
	}
	if a.page != "收藏" {
		t.Fatalf("Space outside player changed page to %q", a.page)
	}
}
