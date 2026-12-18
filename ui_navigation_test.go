package main

import (
	"github.com/egoist/mygo/ui"
	"mygo-player/internal/catalog"
	"mygo-player/internal/plugins"
	"testing"
)

func navigationTestApp(t *testing.T) *app {
	t.Helper()
	client, err := catalog.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newApp(client, nil)
	t.Cleanup(a.cancel)
	attachUITestPlugin(t, a, plugins.Manifest{ID: "library-source", Name: "测试来源", Version: "1", Capabilities: []string{"detail", "resolve", "search"}})
	a.page = "收藏"
	return a
}

// The source menu offers management even when every source has been turned off.
func TestSourceMenuOpensManagement(t *testing.T) {
	a := navigationTestApp(t)
	pm, err := plugins.LoadManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer pm.Close()
	a.pluginManager = pm
	a.source = ""
	a.pluginClients = map[string]*plugins.Client{}
	tt := ui.NewTester(a.view, 1280, 820)
	if err := tt.Click("选择来源"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("管理插件…"); err != nil {
		t.Fatal(err)
	}
	if a.page != "插件" || a.busy {
		t.Fatal("source menu did not open management locally")
	}
}

// Search stays in the sidebar, and Cmd+F focuses it at supported widths.
func TestSearchShortcutFocusesSidebar(t *testing.T) {
	for _, width := range []int{900, 1280} {
		a := navigationTestApp(t)
		tt := ui.NewTester(a.view, width, 820)
		for _, label := range []string{"选择来源", "搜索短剧"} {
			r, ok := tt.Find(label)
			if !ok || r.X < 0 || r.X+r.W > float32(width) {
				t.Fatalf("sidebar control %q outside %dpx window: %+v", label, width, r)
			}
		}
		if err := tt.Click("收起侧栏"); err != nil {
			t.Fatal(err)
		}
		tt.Key(ui.Cmd, ui.KeyF)
		if a.sidebarCollapsed || !tt.Focused("搜索短剧") {
			t.Fatal("search shortcut did not focus the sidebar field")
		}
	}
}

// Source selection and the sidebar toggle stay on the left and clear the
// native controls on either platform.
func TestIntegratedWindowControls(t *testing.T) {
	for _, bar := range []ui.TitleBar{{Height: 40, Left: 86}, {Height: 40, Right: 138}, {Height: 32, Left: 100, Right: 46}} {
		for _, width := range []int{900, 1280} {
			a := navigationTestApp(t)
			a.selected = catalog.Series{ID: "example", Title: "示例"}
			tt := ui.NewTester(a.view, width, 820)
			tt.SetTitleBar(bar)
			r, ok := tt.Find("选择来源")
			if !ok || r.X < bar.Left || r.X+r.W > float32(width)-bar.Right || r.Y < 0 || r.Y+r.H > max(float32(40), bar.Height) {
				t.Fatalf("source overlaps native controls: bar=%+v width=%d source=%+v", bar, width, r)
			}
			toggle, exists := tt.Find("收起侧栏")
			if !exists || toggle.X < r.X+r.W || toggle.X+toggle.W > float32(width)-bar.Right {
				t.Fatalf("sidebar toggle overlaps source/native controls: %+v", toggle)
			}
			if r.W > 100 {
				t.Fatalf("source switcher too wide: %+v", r)
			}
			if toggle.X+toggle.W > musicSidebarWidth || r.X+r.W > musicSidebarWidth {
				t.Fatalf("controls extend past the left sidebar: bar=%+v source=%+v toggle=%+v", bar, r, toggle)
			}
			if err := tt.Click("收起"); err != nil {
				t.Fatalf("detail close covered: %v", err)
			}
			if tt.HasText("资料库") {
				t.Fatal("redundant library heading remains")
			}
			nav, found := tt.Find("收藏")
			if !found || nav.Y >= 105 {
				t.Fatalf("navigation was not moved up: %+v", nav)
			}
			if err := tt.Click("收起侧栏"); err != nil {
				t.Fatal(err)
			}
			if !a.sidebarCollapsed {
				t.Fatal("sidebar did not collapse")
			}
			if _, visible := tt.Find("搜索短剧"); visible {
				t.Fatal("collapsed sidebar search still visible")
			}
			if err := tt.Click("展开侧栏"); err != nil {
				t.Fatal(err)
			}
			if a.sidebarCollapsed {
				t.Fatal("sidebar did not expand")
			}
			if err := tt.Click("选择来源"); err != nil {
				t.Fatal(err)
			}
			if !tt.HasText("管理插件…") {
				t.Fatal("source menu did not open")
			}
		}
	}
}

// Escape closes fullscreen, then the video stage, and then the detail panel.
func TestEscapeClosesVideoAndDetail(t *testing.T) {
	a := navigationTestApp(t)
	a.showPlayer = true
	a.fullscreenVideo = true
	a.dismissActiveLayer()
	if a.fullscreenVideo || !a.showPlayer {
		t.Fatal("escape skipped fullscreen")
	}
	a.selected = catalog.Series{ID: "one"}
	a.dismissActiveLayer()
	if a.showPlayer || a.selected.ID == "" {
		t.Fatal("escape skipped the video stage")
	}
	a.dismissActiveLayer()
	if a.selected.ID != "" || a.page != "收藏" {
		t.Fatal("escape skipped the detail panel")
	}
}

// The bottom mini-player footer has been removed; playback chrome must not
// appear below the player stage or below the library view.
func TestNoFooterMiniPlayerRendered(t *testing.T) {
	for _, showPlayer := range []bool{true, false} {
		a := navigationTestApp(t)
		a.showPlayer = showPlayer
		a.preparing = true
		a.playMessage = "正在准备视频…"
		a.playingSeries = catalog.Series{ID: "s1", Title: "短剧甲"}
		a.playingEpisode = catalog.Episode{ID: "e1", Number: 1}

		tt := ui.NewTester(a.view, 1280, 820)
		for _, label := range []string{"展开播放页", "打开正在播放", "停止播放", "播放或暂停"} {
			if tt.Click(label) == nil {
				t.Fatalf("showPlayer=%v: unexpected footer control %q rendered", showPlayer, label)
			}
		}
	}
}

// The page title lives directly in the unified top titlebar row without
// back/forward navigation buttons, clearing native window controls and the
// sidebar toggle in both expanded and collapsed sidebar states, while player
// and catalog content move up directly beneath the titlebar.
func TestUnifiedTopBarLayoutAndCompactContent(t *testing.T) {
	bars := []ui.TitleBar{
		{Height: 40, Left: 86},             // macOS windowed
		{Height: 40, Left: 0, Right: 0},    // macOS fullscreen
		{Height: 40, Left: 0, Right: 138},  // Windows
		{Height: 32, Left: 100, Right: 46}, // tight custom insets
	}
	for _, bar := range bars {
		barHeight := max(float32(40), bar.Height)
		for _, collapsed := range []bool{false, true} {
			a := navigationTestApp(t)
			a.sidebarCollapsed = collapsed
			a.page = "搜索"
			a.searchedQuery = "测试剧"
			a.showPlayer = true
			a.preparing = true
			a.playMessage = "正在准备视频…"
			a.playingSeries = catalog.Series{ID: "s1", Title: "大乾六皇子"}
			a.playingEpisode = catalog.Episode{ID: "e1", Number: 12}

			tt := ui.NewTester(a.view, 1280, 820)
			tt.SetTitleBar(bar)

			// Back/forward navigation buttons must be completely removed.
			for _, removed := range []string{"后退", "前进"} {
				if _, ok := tt.Find(removed); ok {
					t.Fatalf("bar=%+v collapsed=%v: removed navigation button %q still rendered", bar, collapsed, removed)
				}
			}

			toggleLabel := "收起侧栏"
			if collapsed {
				toggleLabel = "展开侧栏"
			}
			toggle, ok := tt.Find(toggleLabel)
			if !ok {
				t.Fatalf("bar=%+v collapsed=%v: missing %q", bar, collapsed, toggleLabel)
			}
			title, ok := tt.Find("搜索「测试剧」 · 共 0 条")
			if !ok {
				t.Fatalf("bar=%+v collapsed=%v: missing page title in top bar", bar, collapsed)
			}

			// Page title sits on the same top titlebar row and clears both the
			// left controls and right native insets.
			if title.Y < 0 || title.Y+title.H > barHeight {
				t.Fatalf("bar=%+v collapsed=%v: page title outside titlebar height %.0f: title=%+v", bar, collapsed, barHeight, title)
			}
			if title.X < toggle.X+toggle.W+8 {
				t.Fatalf("bar=%+v collapsed=%v: page title overlaps sidebar toggle: toggle=%+v title=%+v", bar, collapsed, toggle, title)
			}
			if title.X+title.W > 1280-bar.Right {
				t.Fatalf("bar=%+v collapsed=%v: page title overlaps right native controls: title=%+v", bar, collapsed, title)
			}
			if !collapsed {
				sidebarRight := float32(musicSidebarWidth)
				if liquidGlass() {
					sidebarRight += 10
				}
				if title.X < sidebarRight {
					t.Fatalf("bar=%+v: expanded sidebar page title starts inside sidebar (%.1f < %.1f)", bar, title.X, sidebarRight)
				}
			}

			// Player info bar sits right beneath the titlebar instead of leaving
			// a second header row above it.
			backToLib, ok := tt.Find("返回剧库")
			if !ok {
				t.Fatalf("bar=%+v collapsed=%v: missing player leave button", bar, collapsed)
			}
			if backToLib.Y < barHeight || backToLib.Y > barHeight+20 {
				t.Fatalf("bar=%+v collapsed=%v: player info bar not compact below titlebar (barHeight=%.0f, btn=%+v)", bar, collapsed, barHeight, backToLib)
			}

			// Clicking the player's 返回剧库 button leaves the player view and
			// reveals the compact catalog view directly beneath the titlebar.
			a.page = "历史"
			a.searchedQuery = ""
			if err := tt.Click("返回剧库"); err != nil {
				t.Fatalf("bar=%+v collapsed=%v: click 返回剧库 failed: %v", bar, collapsed, err)
			}
			if a.showPlayer {
				t.Fatalf("bar=%+v collapsed=%v: 返回剧库 did not leave player", bar, collapsed)
			}
			filterInput, ok := tt.Find("本地筛选")
			if !ok {
				t.Fatalf("bar=%+v collapsed=%v: missing library filter after leaving player", bar, collapsed)
			}
			if filterInput.Y < barHeight || filterInput.Y > barHeight+20 {
				t.Fatalf("bar=%+v collapsed=%v: catalog toolbar not compact below titlebar (barHeight=%.0f, filter=%+v)", bar, collapsed, barHeight, filterInput)
			}
		}
	}
}
