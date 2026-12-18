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

func TestDefaultEpisodeIndex(t *testing.T) {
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

	if idx := a.defaultEpisodeIndex("s1", nil); idx != -1 {
		t.Fatalf("defaultEpisodeIndex empty = %d, want -1", idx)
	}

	// No playing or history -> index 0.
	if idx := a.defaultEpisodeIndex("s1", eps); idx != 0 {
		t.Fatalf("defaultEpisodeIndex without history = %d, want 0", idx)
	}

	// History episode (episode 45, index 44).
	a.library.History = map[string]catalog.Progress{
		"s1": {Series: catalog.Series{ID: "s1"}, Episode: catalog.Episode{ID: "ep-45", Number: 45}},
	}
	if idx := a.defaultEpisodeIndex("s1", eps); idx != 44 {
		t.Fatalf("defaultEpisodeIndex from history = %d, want 44", idx)
	}

	// History fallback by episode number when ID changed.
	a.library.History["s1"] = catalog.Progress{
		Series:  catalog.Series{ID: "s1"},
		Episode: catalog.Episode{ID: "old-id", Number: 32},
	}
	if idx := a.defaultEpisodeIndex("s1", eps); idx != 31 {
		t.Fatalf("defaultEpisodeIndex from history number = %d, want 31", idx)
	}

	// Playing another series still falls back to this series's history.
	a.playingSeries = catalog.Series{ID: "other"}
	a.playingEpisode = catalog.Episode{ID: "ep-70", Number: 70}
	if idx := a.defaultEpisodeIndex("s1", eps); idx != 31 {
		t.Fatalf("defaultEpisodeIndex playing other series = %d, want 31", idx)
	}

	// Playing episode in the same series (episode 65, index 64) takes precedence over history.
	a.playingSeries = catalog.Series{ID: "s1"}
	a.playingEpisode = catalog.Episode{ID: "ep-65", Number: 65}
	if idx := a.defaultEpisodeIndex("s1", eps); idx != 64 {
		t.Fatalf("defaultEpisodeIndex from playing episode = %d, want 64", idx)
	}
}

func TestDetailEpisodesNoPaginationAndAutoScroll(t *testing.T) {
	makeEps := func(n int) []catalog.Episode {
		eps := make([]catalog.Episode, n)
		for i := range eps {
			eps[i] = catalog.Episode{ID: fmt.Sprintf("ep-%d", i+1), Number: i + 1}
		}
		return eps
	}
	newTestApp := func(t *testing.T) *app {
		t.Helper()
		client, err := catalog.New(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		a := newApp(client, nil)
		t.Cleanup(a.cancel)
		return a
	}

	t.Run("all episodes rendered without segment pagination", func(t *testing.T) {
		a := newTestApp(t)
		a.selected = catalog.Series{ID: "s-all", Title: "全集展示"}
		a.episodes = makeEps(75)
		tt := ui.NewTester(a.view, 1280, 820)
		if tt.HasText("1-30") || tt.HasText("31-60") {
			t.Fatalf("segment pagination buttons should be removed")
		}
		if !tt.HasText("1") || !tt.HasText("31") || !tt.HasText("75") {
			t.Fatalf("expected all 75 episodes to be rendered without 30-episode truncation")
		}
		if a.detailEpisodeScroll.Y != 0 {
			t.Fatalf("new series without history should start at top, got Y=%v", a.detailEpisodeScroll.Y)
		}
	})

	t.Run("auto scrolls to playing episode and does not hijack manual scroll", func(t *testing.T) {
		a := newTestApp(t)
		eps := makeEps(100)
		a.selected = catalog.Series{ID: "s-play", Title: "正在播放剧"}
		a.playingSeries = a.selected
		a.playingEpisode = eps[55] // episode 56
		a.episodes = eps

		tt := ui.NewTester(a.view, 1280, 720)
		if a.detailEpisodeScroll.MaxY <= 0 {
			t.Fatalf("expected scrollable episode list, got MaxY=%v", a.detailEpisodeScroll.MaxY)
		}
		autoY := a.detailEpisodeScroll.Y
		if autoY <= 0 || autoY >= a.detailEpisodeScroll.MaxY {
			t.Fatalf("expected auto scroll into middle range (0, %v), got Y=%v", a.detailEpisodeScroll.MaxY, autoY)
		}
		if r, ok := tt.Find("56"); !ok || r.Y < 0 || r.Y+r.H > 720 {
			t.Fatalf("playing episode 56 should be visible in viewport, ok=%v rect=%+v", ok, r)
		}

		// Subsequent frames keep the same position and do not re-trigger.
		tt.Frame()
		if a.detailEpisodeScroll.Y != autoY {
			t.Fatalf("scroll Y drifted on next frame: got %v, want %v", a.detailEpisodeScroll.Y, autoY)
		}

		// User manually scrolls upward: must NOT be pulled back to autoY.
		tt.Move(1130, 500)
		tt.Scroll(1130, 500, 0, -180)
		manualY := a.detailEpisodeScroll.Y
		if manualY >= autoY {
			t.Fatalf("expected manual upward scroll to reduce Y from %v, got %v", autoY, manualY)
		}
		tt.Frame()
		tt.Frame()
		if a.detailEpisodeScroll.Y != manualY {
			t.Fatalf("manual scroll was hijacked: got %v, want %v", a.detailEpisodeScroll.Y, manualY)
		}
	})

	t.Run("auto scrolls to history episode when not playing", func(t *testing.T) {
		a := newTestApp(t)
		eps := makeEps(100)
		a.selected = catalog.Series{ID: "s-hist", Title: "历史记录剧"}
		a.library.History = map[string]catalog.Progress{
			"s-hist": {Series: a.selected, Episode: eps[63]}, // episode 64
		}
		a.episodes = eps

		tt := ui.NewTester(a.view, 1280, 720)
		if a.detailEpisodeScroll.Y <= 0 || a.detailEpisodeScroll.Y > a.detailEpisodeScroll.MaxY {
			t.Fatalf("expected auto scroll to history episode within (0, %v], got Y=%v", a.detailEpisodeScroll.MaxY, a.detailEpisodeScroll.Y)
		}
		if r, ok := tt.Find("64"); !ok || r.Y < 0 || r.Y+r.H > 720 {
			t.Fatalf("history episode 64 should be visible in viewport, ok=%v rect=%+v", ok, r)
		}
	})

	t.Run("boundary clamps last episode to MaxY", func(t *testing.T) {
		a := newTestApp(t)
		eps := makeEps(100)
		a.selected = catalog.Series{ID: "s-end", Title: "末集剧"}
		a.playingSeries = a.selected
		a.playingEpisode = eps[len(eps)-1] // episode 100
		a.episodes = eps

		tt := ui.NewTester(a.view, 1280, 720)
		if a.detailEpisodeScroll.MaxY <= 0 {
			t.Fatalf("expected MaxY > 0, got %v", a.detailEpisodeScroll.MaxY)
		}
		if a.detailEpisodeScroll.Y != a.detailEpisodeScroll.MaxY {
			t.Fatalf("last episode scroll Y = %v, want clamped MaxY=%v", a.detailEpisodeScroll.Y, a.detailEpisodeScroll.MaxY)
		}
		if r, ok := tt.Find("100"); !ok || r.Y < 0 || r.Y+r.H > 720 {
			t.Fatalf("last episode 100 should be visible in viewport, ok=%v rect=%+v", ok, r)
		}
	})

	t.Run("async episode arrival triggers auto scroll once and reopening re-triggers", func(t *testing.T) {
		a := newTestApp(t)
		eps := makeEps(100)
		a.selected = catalog.Series{ID: "s-async", Title: "异步加载剧"}
		a.playingSeries = a.selected
		a.playingEpisode = eps[47] // episode 48
		a.detailBusy = true
		a.episodes = nil

		// Frame 1: loading state, no episodes yet.
		tt := ui.NewTester(a.view, 1280, 720)
		if !a.detailEpisodeScrollPending {
			t.Fatalf("scroll should remain pending while episodes are still loading")
		}
		if a.detailEpisodeScroll.Y != 0 {
			t.Fatalf("loading state should stay at Y=0, got %v", a.detailEpisodeScroll.Y)
		}

		// Frame 2: episodes arrive asynchronously.
		a.detailBusy = false
		a.episodes = eps
		tt.Frame()
		if a.detailEpisodeScrollPending {
			t.Fatalf("scroll pending flag should be cleared after episodes arrive")
		}
		firstY := a.detailEpisodeScroll.Y
		if firstY <= 0 {
			t.Fatalf("expected auto scroll after async arrival, got Y=%v", firstY)
		}

		// Close detail pane, advance playing episode, then reopen same series.
		a.selected = catalog.Series{}
		tt.Frame()
		a.playingEpisode = eps[87] // episode 88
		a.selected = a.playingSeries
		tt.Frame()
		if a.detailEpisodeScroll.Y <= firstY {
			t.Fatalf("reopening same series at later episode should scroll further down: got %v, prev %v", a.detailEpisodeScroll.Y, firstY)
		}
	})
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

func TestCleanupStalePluginPlaybackTempDirs(t *testing.T) {
	dataDir := t.TempDir()
	tempDir := t.TempDir()
	now := time.Now()
	staleTime := now.Add(-(stalePluginPlaybackTempMaxAge + time.Hour))
	freshTime := now.Add(-10 * time.Minute)

	mkDirWithFile := func(name, file string, size int, dirMod, fileMod time.Time) string {
		t.Helper()
		dir := filepath.Join(tempDir, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if file != "" {
			fp := filepath.Join(dir, file)
			if err := os.WriteFile(fp, make([]byte, size), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(fp, fileMod, fileMod); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(dir, dirMod, dirMod); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	// Stale plugin playback directories that MUST be cleaned up.
	staleA := mkDirWithFile("alpha-playback-111", "seg.ts", 200, staleTime, staleTime)
	staleB := mkDirWithFile("beta_2-playback-222", "index.m3u8", 80, staleTime, staleTime)

	// Active/recent playback directories that MUST NOT be deleted.
	activeDir := mkDirWithFile("alpha-playback-active", "seg.ts", 150, freshTime, freshTime)
	oldDirFreshFile := mkDirWithFile("beta-playback-busy", "live.ts", 90, staleTime, freshTime)

	// Unrelated directories and regular files that MUST NOT be deleted.
	unrelatedDir := mkDirWithFile("other-temp-123", "keep.txt", 40, staleTime, staleTime)
	invalidPrefixDir := mkDirWithFile("UPPER-playback-999", "keep.txt", 40, staleTime, staleTime)
	regularFile := filepath.Join(tempDir, "alpha-playback-file")
	if err := os.WriteFile(regularFile, make([]byte, 30), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(regularFile, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	count, totalBytes := tempCacheSummaryFor(dataDir, tempDir, now)
	if count != 2 || totalBytes != 280 {
		t.Fatalf("tempCacheSummaryFor = (%d, %d), want (2, 280)", count, totalBytes)
	}

	removed, freed, err := clearTempCacheFor(dataDir, tempDir, now)
	if err != nil {
		t.Fatalf("clearTempCacheFor err = %v", err)
	}
	if removed != 2 || freed != 280 {
		t.Fatalf("clearTempCacheFor = (%d, %d), want (2, 280)", removed, freed)
	}

	for _, gone := range []string{staleA, staleB} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected stale playback dir %s to be removed, stat err = %v", gone, err)
		}
	}
	for _, keep := range []string{activeDir, oldDirFreshFile, unrelatedDir, invalidPrefixDir, regularFile} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to be preserved, stat err = %v", keep, err)
		}
	}

	// Verify startup helper removes another stale dir independently.
	staleStartup := mkDirWithFile("gamma-playback-333", "chunk.mp4", 128, staleTime, staleTime)
	rm, fb, err := cleanupStalePluginPlaybackTempDirs(tempDir, now, stalePluginPlaybackTempMaxAge)
	if err != nil || rm != 1 || fb != 128 {
		t.Fatalf("cleanupStalePluginPlaybackTempDirs = (%d, %d, %v), want (1, 128, nil)", rm, fb, err)
	}
	if _, err := os.Stat(staleStartup); !os.IsNotExist(err) {
		t.Fatalf("expected startup stale dir %s to be removed, stat err = %v", staleStartup, err)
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
