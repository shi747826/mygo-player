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

// Back and forward must restore library pages, and a new visit discards forward history.
func TestLibraryNavigationBackForward(t *testing.T) {
	a := navigationTestApp(t)
	tt := ui.NewTester(a.view, 1280, 820)
	if err := tt.Click("历史"); err != nil {
		t.Fatal(err)
	}
	if a.page != "历史" || len(a.navHistory) != 1 {
		t.Fatal("visit did not enter history")
	}
	tt.Key(ui.Cmd, ui.KeyBracketLeft)
	if a.page != "收藏" || len(a.navForward) != 1 {
		t.Fatal("back did not restore favorites")
	}
	tt.Key(ui.Cmd, ui.KeyBracketRight)
	if a.page != "历史" || len(a.navForward) != 0 {
		t.Fatal("keyboard forward did not restore history")
	}
	tt.Key(ui.Cmd, ui.KeyBracketLeft)
	if err := tt.Click("插件"); err != nil {
		t.Fatal(err)
	}
	if a.page != "插件" || len(a.navForward) != 0 {
		t.Fatal("new visit kept stale forward pages")
	}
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

// Editing the search field must not rewrite the query stored in page history.
func TestSearchHistoryUsesSubmittedQuery(t *testing.T) {
	a := navigationTestApp(t)
	a.page = "搜索"
	a.searchedQuery = "都市"
	a.query = "正在输入"
	a.navigate("收藏", "")
	if len(a.navHistory) != 1 || a.navHistory[0].Query != "都市" {
		t.Fatal("typing changed previous search route")
	}
}

// Back closes the video stage and then the detail panel before leaving the page.
func TestBackClosesVideoBeforeNavigation(t *testing.T) {
	a := navigationTestApp(t)
	a.showPlayer = true
	a.fullscreenVideo = true
	a.goBack()
	if a.fullscreenVideo || !a.showPlayer {
		t.Fatal("back skipped fullscreen")
	}
	a.selected = catalog.Series{ID: "one"}
	a.goBack()
	if a.showPlayer || a.selected.ID == "" {
		t.Fatal("back skipped the video stage")
	}
	a.goBack()
	if a.selected.ID != "" || a.page != "收藏" {
		t.Fatal("back skipped the detail panel")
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
