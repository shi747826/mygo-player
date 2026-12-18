package main

import (
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"mygo-player/pluginapi"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"mygo-player/internal/catalog"
	"mygo-player/internal/plugins"
)

func TestPluginManagementWithNoEnabledSources(t *testing.T) {
	dir := t.TempDir()
	pm, err := plugins.LoadManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer pm.Close()
	catalogClient, err := catalog.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(catalogClient, nil)
	defer a.cancel()
	a.pluginManager = pm
	a.pluginClients = map[string]*plugins.Client{}
	a.source = ""
	a.loadPage("推荐", false)
	if a.page != "插件" || a.busy {
		t.Fatalf("disabled sources started catalog: page=%s busy=%v", a.page, a.busy)
	}
	tt := ui.NewTester(a.view, 1280, 820)
	if len(a.pluginManager.Manifests()) != 0 {
		t.Fatal("render enabled a source")
	}
	if preview := os.Getenv("MYGO_PLAYER_PLUGIN_PREVIEW"); preview != "" {
		tt = ui.NewTester(a.view, 1280, 820)
		f, err := os.Create(preview)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPluginNavigationUsesManifest(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	attachUITestPlugin(t, a, plugins.Manifest{ID: "third-source", Name: "第三个来源", Version: "1", Capabilities: []string{"detail", "resolve", "discover", "search"}, Navigation: []plugins.Navigation{{Label: "自定义推荐", Value: "推荐"}}, Filters: []plugins.Filter{{Label: "频道", Value: "channel", Options: []plugins.Option{{Label: "测试频道", Value: "test"}}}}})
	a.page = "推荐"
	tt := ui.NewTester(a.view, 1280, 820)
	for _, text := range []string{"自定义推荐", "测试频道"} {
		if !tt.HasText(text) {
			t.Fatalf("manifest ignored %q: %v", text, tt.Texts())
		}
	}
	if tt.HasText("真人剧") {
		t.Fatal("hardcoded filters leaked into plugin navigation")
	}
}

func TestPluginPageHasNoCatalogRequest(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	ctx, cancel := context.WithCancel(a.ctx)
	a.ctx = ctx
	defer cancel()
	a.loadPage("插件", false)
	if a.busy || a.page != "插件" {
		t.Fatal("plugin page triggered remote load")
	}
}

func TestClearHLSPreloadsWithoutPreparedSession(t *testing.T) {
	c := newEpisodeCache(context.Background(), &releaseRecorder{}, "")
	c.mu.Lock()
	c.ready["s:1"] = &preparedEpisode{media: pluginapi.Media{URL: "http://127.0.0.1/example"}}
	c.mu.Unlock()
	a := &app{episodeCache: c, episodeCacheKey: "test-series"}
	a.clearPreloads()
	c.mu.Lock()
	defer c.mu.Unlock()
	if a.episodeCache != nil || a.episodeCacheKey != "" || len(c.ready) != 0 || !c.closed {
		t.Fatal("preloads retained")
	}
}

func TestDisablingLastSourceResetsSourceRoute(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	attachUITestPlugin(t, a, plugins.Manifest{ID: "third-source", Name: "测试来源", Version: "1", Capabilities: []string{"detail", "resolve"}})
	a.page = "插件"
	a.searchedQuery = "old query"
	a.query = "draft"
	a.channel = "old-channel"
	a.hgSort = "old-sort"
	a.channelSel = 2
	a.hgSortSel = 1
	a.setPluginEnabled("third-source", false)
	if a.pluginBusy || a.source != "" || a.channel != "" || a.hgSort != "" || a.query != "" || a.searchedQuery != "" || a.page != "插件" {
		t.Fatalf("stale route after disable: source=%q channel=%q sort=%q query=%q", a.source, a.channel, a.hgSort, a.query)
	}
	if a.sourceSearch["third-source"] != "old query" {
		t.Fatal("source search memory lost")
	}
}

func TestPluginInstallCanBeCanceledFromPage(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	pm, err := plugins.LoadManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer pm.Close()
	a.pluginManager = pm
	a.page = "插件"
	a.pluginBusy = true
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	a.pluginInstallCancel = cancel
	a.pluginMessage = pluginInstallStage("github:release")
	tt := ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("正在连接 GitHub，获取插件版本…") {
		t.Fatal("installation stage is hidden")
	}
	if err := tt.Click("取消安装"); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != context.Canceled || a.pluginMessage != "正在取消安装…" {
		t.Fatal("cancel button did not cancel installation")
	}
}

func TestLegacyPluginUpdateOptionsAndCancellation(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	const id = "legacy-source"
	attachUITestPlugin(t, a, plugins.Manifest{ID: id, Name: "测试来源", Version: "1.0.0", Capabilities: []string{"detail", "resolve"}})
	a.page = "插件"
	tt := ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("测试来源") {
		t.Fatalf("missing installed plugin row: %v", tt.Texts())
	}
	if tt.HasText("选择 ZIP…") {
		t.Fatal("plugin install drawer should stay collapsed by default")
	}
	if err := tt.Click("安装插件…"); err != nil {
		t.Fatal(err)
	}
	if !a.showPluginInstall || !tt.HasText("选择 ZIP…") {
		t.Fatalf("plugin install drawer did not open: %v", tt.Texts())
	}
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	a.pluginTasks = map[string]*pluginUpdateTask{
		id: {
			id:      id,
			running: true,
			cancel:  cancel,
			stage:   "github:release",
		},
	}
	tt = ui.NewTester(a.view, 1280, 820)
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("cancel button did not cancel the plugin update")
	}
}

func TestTopRightPlayerUpdateFlow(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	a.page = "推荐"

	// No update yet: top-right update button stays hidden.
	tt := ui.NewTester(a.view, 1280, 820)
	if tt.HasText("更新") {
		t.Fatal("update button should stay hidden when no newer release exists")
	}

	// Newer version detected: top-right "更新" button appears (no changelog modal).
	a.playerUpdate.latestRelease = &plugins.ReleaseInfo{
		Tag: "v0.3.31", Version: "0.3.31",
	}
	tt = ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("更新") {
		t.Fatalf("expected top-right update button: %v", tt.Texts())
	}

	// Downloading: top-right button turns into same-sized percentage pill.
	a.playerUpdate.busy = true
	a.playerUpdate.progress = 64
	tt = ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("64%") {
		t.Fatalf("expected 64%% pill in top-right: %v", tt.Texts())
	}

	// 100% completed: restart modal appears.
	a.playerUpdate.busy = false
	a.playerUpdate.progress = 100
	a.playerUpdate.installed = true
	a.playerUpdate.showRestartDialog = true
	tt = ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("更新已准备就绪") || !tt.HasText("重启更新") {
		t.Fatalf("expected restart modal at 100%%: %v", tt.Texts())
	}
}

func TestPluginPageInlineProgressAndPerPluginError(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	const id = "demo-source"
	attachUITestPlugin(t, a, plugins.Manifest{ID: id, Name: "测试插件", Version: "1.0.0", Capabilities: []string{"detail", "resolve"}})
	a.page = "插件"
	a.pluginReleases.available = map[string]plugins.ReleaseInfo{
		id: {Tag: "v2.0.0", Version: "2.0.0"},
	}

	// While player update is busy, plugin update controls remain available and banner is non-blocking.
	a.playerUpdate.busy = true
	a.playerUpdate.progress = 42
	tt := ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("主程序正在更新（42%），可同时更新插件") {
		t.Fatalf("expected non-blocking player-update banner, got: %v", tt.Texts())
	}

	// While plugin update is in progress, show inline progress + inline cancel.
	a.playerUpdate.busy = false
	ctx, cancel := context.WithCancel(a.ctx)
	defer cancel()
	a.pluginTasks = map[string]*pluginUpdateTask{
		id: {
			id:              id,
			running:         true,
			cancel:          cancel,
			stage:           "github:download",
			downloadedBytes: 2936012, // ~2.8 MB
			totalBytes:      7130316, // ~6.8 MB
			speedBytes:      1258291, // ~1.2 MB/s
		},
	}
	tt = ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("下载 41% (2.8 MB/6.8 MB · 1.2 MB/s)") {
		t.Fatalf("expected inline progress text, got: %v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatalf("expected inline cancel button: %v", err)
	}
	if ctx.Err() != context.Canceled {
		t.Fatal("inline cancel button did not cancel context")
	}

	// On per-plugin failure, row displays independent error + retry + dismiss.
	retried := false
	a.pluginTasks = map[string]*pluginUpdateTask{
		id: {
			id:          id,
			running:     false,
			errStage:    "下载插件安装包",
			errMessage:  "下载插件安装包失败：下载停滞超时",
			retryAction: func() { retried = true },
		},
	}
	tt = ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("下载插件安装包失败：下载停滞超时") {
		t.Fatalf("expected per-plugin error row, got: %v", tt.Texts())
	}
	if err := tt.Click("重试"); err != nil {
		t.Fatalf("expected retry button: %v", err)
	}
	if !retried {
		t.Fatal("retry button did not invoke retry action")
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatalf("expected dismiss button: %v", err)
	}
	if _, ok := a.pluginTaskSnapshot(id); ok {
		t.Fatal("dismiss button did not clear failed plugin task")
	}
}

func TestConcurrentPlayerAndPluginUpdate(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	const id = "demo-source"
	attachUITestPlugin(t, a, plugins.Manifest{ID: id, Name: "测试插件", Version: "1.0.0", Capabilities: []string{"detail", "resolve"}})
	a.page = "插件"
	a.pluginReleases.available = map[string]plugins.ReleaseInfo{
		id: {Tag: "v2.0.0", Version: "2.0.0"},
	}

	playerStarted := make(chan struct{})
	pluginStarted := make(chan struct{})
	releaseBoth := make(chan struct{})
	var doneWG sync.WaitGroup
	doneWG.Add(2)

	a.playerUpdateRunner = func(ctx context.Context, onProgress func(downloaded, total int64)) error {
		defer doneWG.Done()
		onProgress(50, 100)
		close(playerStarted)
		<-releaseBoth
		onProgress(100, 100)
		return nil
	}
	a.pluginUpdateRunner = func(ctx context.Context, pid, input, tag string, progress func(plugins.DownloadProgress)) error {
		defer doneWG.Done()
		progress(plugins.DownloadProgress{Stage: "github:download", DownloadedBytes: 1024, TotalBytes: 2048, SpeedBytesPerSec: 2048})
		close(pluginStarted)
		<-releaseBoth
		return nil
	}

	// Start main app update first, then start plugin update while main app is busy.
	a.startPlayerUpdate()
	select {
	case <-playerStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for player update to start")
	}
	a.updatePlugin(id, "")
	select {
	case <-pluginStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("plugin update was blocked while player update was busy")
	}

	if !a.playerUpdate.busy || !a.isPluginTaskRunning(id) {
		t.Fatalf("expected both player and plugin updates active concurrently, playerBusy=%v pluginRunning=%v", a.playerUpdate.busy, a.isPluginTaskRunning(id))
	}

	close(releaseBoth)
	doneWG.Wait()

	// Wait briefly for runOnUI completion callbacks.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.uiUpdateMu.Lock()
		done := !a.playerUpdate.busy && a.playerUpdate.installed && !a.isPluginTaskRunning(id)
		a.uiUpdateMu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.uiUpdateMu.Lock()
	defer a.uiUpdateMu.Unlock()
	if !a.playerUpdate.installed || a.isPluginTaskRunning(id) {
		t.Fatalf("expected both updates to finish cleanly: playerInstalled=%v pluginRunning=%v", a.playerUpdate.installed, a.isPluginTaskRunning(id))
	}
}

func TestConcurrentMultiPluginUpdates(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	attachUITestPlugins(t, a,
		plugins.Manifest{ID: "plugin-a", Name: "插件甲", Version: "1.0.0", Capabilities: []string{"detail", "resolve"}},
		plugins.Manifest{ID: "plugin-b", Name: "插件乙", Version: "1.0.0", Capabilities: []string{"detail", "resolve"}},
	)
	a.page = "插件"
	a.pluginReleases.available = map[string]plugins.ReleaseInfo{
		"plugin-a": {Tag: "v1.1.0", Version: "1.1.0"},
		"plugin-b": {Tag: "v1.2.0", Version: "1.2.0"},
	}

	startedA := make(chan struct{})
	startedB := make(chan struct{})
	releaseA := make(chan struct{})
	releaseB := make(chan struct{})

	a.pluginUpdateRunner = func(ctx context.Context, id, input, tag string, progress func(plugins.DownloadProgress)) error {
		switch id {
		case "plugin-a":
			progress(plugins.DownloadProgress{Stage: "github:download", DownloadedBytes: 1 << 20, TotalBytes: 4 << 20, SpeedBytesPerSec: 512 << 10})
			close(startedA)
			select {
			case <-releaseA:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		case "plugin-b":
			progress(plugins.DownloadProgress{Stage: "github:download", DownloadedBytes: 3 << 20, TotalBytes: 4 << 20, SpeedBytesPerSec: 1 << 20})
			close(startedB)
			select {
			case <-releaseB:
				return errors.New("network reset")
			case <-ctx.Done():
				return ctx.Err()
			}
		default:
			return errors.New("unexpected plugin id")
		}
	}

	a.updatePlugin("plugin-a", "")
	a.updatePlugin("plugin-b", "")

	// Both must reach download stage concurrently.
	select {
	case <-startedA:
	case <-time.After(3 * time.Second):
		t.Fatal("plugin-a did not start")
	}
	select {
	case <-startedB:
	case <-time.After(3 * time.Second):
		t.Fatal("plugin-b was serialized behind plugin-a")
	}

	if got := a.activePluginTaskCount(); got != 2 {
		t.Fatalf("expected 2 concurrent plugin tasks, got %d", got)
	}

	// Render page and verify concurrent summary banner + both inline progress pills.
	a.uiUpdateMu.Lock()
	tt := ui.NewTester(a.view, 1280, 820)
	a.uiUpdateMu.Unlock()
	if !tt.HasText("正在并发更新 2 个插件…") {
		t.Fatalf("expected concurrent banner, got: %v", tt.Texts())
	}
	if !tt.HasText("下载 25% (1.0 MB/4.0 MB · 512 KB/s)") || !tt.HasText("下载 75% (3.0 MB/4.0 MB · 1.0 MB/s)") {
		t.Fatalf("expected both inline progress pills, got: %v", tt.Texts())
	}

	// Complete plugin-a with success and plugin-b with failure independently.
	close(releaseA)
	close(releaseB)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if a.activePluginTaskCount() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.activePluginTaskCount() != 0 {
		t.Fatalf("expected all plugin tasks to settle, remaining=%d", a.activePluginTaskCount())
	}
	if _, ok := a.pluginTaskSnapshot("plugin-a"); ok {
		t.Fatal("succeeded plugin-a task should be cleared")
	}
	taskB, ok := a.pluginTaskSnapshot("plugin-b")
	if !ok || taskB.errMessage == "" || taskB.retryAction == nil {
		t.Fatalf("failed plugin-b task should retain independent error and retry action: %+v", taskB)
	}
}

func TestUpdateAllAvailable(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	attachUITestPlugins(t, a,
		plugins.Manifest{ID: "plugin-a", Name: "插件甲", Version: "1.0.0", Capabilities: []string{"detail", "resolve"}},
		plugins.Manifest{ID: "plugin-b", Name: "插件乙", Version: "1.0.0", Capabilities: []string{"detail", "resolve"}},
	)
	a.page = "插件"

	// Only 1 plugin available and no player update -> "全部更新" button stays hidden.
	a.pluginReleases.available = map[string]plugins.ReleaseInfo{
		"plugin-a": {Tag: "v1.1.0", Version: "1.1.0"},
	}
	tt := ui.NewTester(a.view, 1280, 820)
	if tt.HasText("全部更新") {
		t.Fatal("update-all button should stay hidden when only 1 item has an update")
	}

	// 1 plugin + main app update -> "全部更新" appears and starts both concurrently.
	playerStarted := make(chan struct{})
	pluginAStarted := make(chan struct{})
	release := make(chan struct{})
	a.playerUpdate.latestRelease = &plugins.ReleaseInfo{Tag: "v0.9.0", Version: "0.9.0"}
	a.playerUpdateRunner = func(ctx context.Context, onProgress func(downloaded, total int64)) error {
		close(playerStarted)
		<-release
		return nil
	}
	a.pluginUpdateRunner = func(ctx context.Context, id, input, tag string, progress func(plugins.DownloadProgress)) error {
		if id == "plugin-a" {
			close(pluginAStarted)
		}
		<-release
		return nil
	}

	tt = ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("全部更新") {
		t.Fatalf("expected update-all button when main app + 1 plugin have updates: %v", tt.Texts())
	}
	if err := tt.Click("全部更新"); err != nil {
		t.Fatalf("failed to click update-all: %v", err)
	}
	select {
	case <-playerStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("update-all did not start player update")
	}
	select {
	case <-pluginAStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("update-all did not start plugin-a update")
	}
	close(release)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.uiUpdateMu.Lock()
		done := !a.playerUpdate.busy && a.activePluginTaskCount() == 0
		a.uiUpdateMu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// >=2 plugins available without player update -> "全部更新" appears and starts all plugins concurrently.
	a.playerUpdate = playerUpdateState{}
	a.playerUpdateRunner = nil
	a.pluginReleases.available = map[string]plugins.ReleaseInfo{
		"plugin-a": {Tag: "v1.1.0", Version: "1.1.0"},
		"plugin-b": {Tag: "v1.2.0", Version: "1.2.0"},
	}
	startedA2 := make(chan struct{})
	startedB2 := make(chan struct{})
	release2 := make(chan struct{})
	a.pluginUpdateRunner = func(ctx context.Context, id, input, tag string, progress func(plugins.DownloadProgress)) error {
		switch id {
		case "plugin-a":
			close(startedA2)
		case "plugin-b":
			close(startedB2)
		}
		<-release2
		return nil
	}
	tt = ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("全部更新") {
		t.Fatalf("expected update-all button when >=2 plugins have updates: %v", tt.Texts())
	}
	if err := tt.Click("全部更新"); err != nil {
		t.Fatalf("failed to click update-all for multi-plugin: %v", err)
	}
	select {
	case <-startedA2:
	case <-time.After(3 * time.Second):
		t.Fatal("update-all did not start plugin-a")
	}
	select {
	case <-startedB2:
	case <-time.After(3 * time.Second):
		t.Fatal("update-all did not start plugin-b")
	}
	close(release2)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if a.activePluginTaskCount() == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRestartDialogDisabledWhilePluginUpdating(t *testing.T) {
	cl, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(cl, nil)
	defer a.cancel()
	attachUITestPlugin(t, a, plugins.Manifest{ID: "demo-source", Name: "测试插件", Version: "1.0.0", Capabilities: []string{"detail", "resolve"}})
	a.page = "推荐"

	relaunched := false
	a.relaunchFunc = func() { relaunched = true }
	a.playerUpdate.installed = true
	a.playerUpdate.showRestartDialog = true
	a.pluginTasks = map[string]*pluginUpdateTask{
		"demo-source": {
			id:      "demo-source",
			running: true,
			stage:   "github:download",
		},
	}

	// While plugin update is running, restart confirm button is disabled and wait hint is shown.
	tt := ui.NewTester(a.view, 1280, 820)
	if !tt.HasText("当前有插件正在更新，等待插件更新完成后即可重启") {
		t.Fatalf("expected wait hint in restart dialog, got: %v", tt.Texts())
	}
	_ = tt.Click("重启更新")
	if relaunched || !a.playerUpdate.showRestartDialog {
		t.Fatal("restart button should be disabled while plugin update is in progress")
	}

	// Once all plugin updates complete, hint disappears and restart button becomes clickable.
	a.pluginTasksMu.Lock()
	delete(a.pluginTasks, "demo-source")
	a.pluginTasksMu.Unlock()

	tt = ui.NewTester(a.view, 1280, 820)
	if tt.HasText("当前有插件正在更新，等待插件更新完成后即可重启") {
		t.Fatalf("wait hint should disappear after plugin updates finish: %v", tt.Texts())
	}
	if err := tt.Click("重启更新"); err != nil {
		t.Fatalf("expected enabled restart button: %v", err)
	}
	if !relaunched || a.playerUpdate.showRestartDialog {
		t.Fatal("restart button did not trigger relaunch after plugin updates completed")
	}
}

// UI fixtures register a manifest without launching an executable or source SDK.
func attachUITestPlugin(t *testing.T, a *app, m plugins.Manifest) {
	t.Helper()
	attachUITestPlugins(t, a, m)
}

func attachUITestPlugins(t *testing.T, a *app, manifests ...plugins.Manifest) {
	t.Helper()
	dir := t.TempDir()
	for _, m := range manifests {
		root := filepath.Join(dir, "plugins", m.ID)
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		m.Runtime = plugins.Runtime{Type: "exec", ProtocolVersion: pluginapi.ProtocolVersion, Executable: "fixture"}
		raw, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "plugin.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "fixture"), []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	pm, err := plugins.LoadManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pm.Close() })
	for _, m := range manifests {
		if err := pm.SetEnabled(m.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	a.pluginManager = pm
	if len(manifests) > 0 {
		a.source = manifests[0].ID
	}
}
