package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"mygo-player/internal/plugins"
)

const playerGitHubRepo = "https://github.com/shi747826/mygo-player"

type playerUpdateState struct {
	available     *mygo.Update
	latestRelease *plugins.ReleaseInfo
	busy          bool
	installed     bool
	dismissed     bool
	message       string
}

type pluginReleasesState struct {
	available map[string]plugins.ReleaseInfo
	dismissed bool
}

func (a *app) hasAnyPendingUpdate() bool {
	if a.playerUpdate.available != nil || a.playerUpdate.latestRelease != nil || a.playerUpdate.installed {
		return true
	}
	return len(a.pluginReleases.available) > 0
}

// globalUpdateBanner shows a compact dismissible update bar at the top of the
// main view whenever a newer player or plugin release is detected on launch.
func (a *app) globalUpdateBanner(c *ui.Context) {
	pState := &a.playerUpdate
	if (pState.installed || pState.available != nil || pState.latestRelease != nil) && !pState.dismissed {
		bar := ui.Row(c.Key("global-player-update-banner")).FillWidth().Margin(0, 28, 10, 28).Padding(10, 14).Gap(10).
			AlignItems(ui.Center).Radius(12).Background(appleBlue.Alpha(.10)).Border(1, appleBlue.Alpha(.28))
		bar.Children(func() {
			symbol(c, "arrow.down.circle.fill", 18, appleBlue)
			text := ""
			switch {
			case pState.installed:
				text = "播放器新版本已下载完成，重启后生效。"
			case pState.busy && pState.message != "":
				text = pState.message
			case pState.available != nil:
				text = "发现新版本 v" + pState.available.Version + "，点击即可直接下载更新。"
			case pState.latestRelease != nil:
				text = "发现新版本 v" + pState.latestRelease.Version + "，点击即可下载。"
			}
			ui.Text(c, text).Grow(1).MinWidth(0).FontSize(13).FontWeight(500).TextColor(appleInk).SingleLine()
			switch {
			case pState.installed:
				primaryButton(c.Key("banner-relaunch"), "立即重启").Disabled(a.pluginBusy).OnClick(func() {
					a.shutdown()
					mygo.App.Relaunch()
				})
			case pState.available != nil:
				primaryButton(c.Key("banner-install-player"), "立即更新").Disabled(pState.busy || a.pluginBusy).OnClick(a.installPlayerUpdate)
			case pState.latestRelease != nil:
				rel := *pState.latestRelease
				primaryButton(c.Key("banner-download-player"), "立即下载").OnClick(func() {
					target := rel.DownloadURL
					if target == "" {
						target = rel.PageURL
					}
					_ = mygo.Shell.OpenExternal(target)
				})
			}
			button(c.Key("banner-dismiss-player"), "稍后").OnClick(func() { pState.dismissed = true })
		})
		return
	}

	if len(a.pluginReleases.available) > 0 && !a.pluginReleases.dismissed && a.pluginManager != nil {
		var firstID, firstName, firstVer string
		var names []string
		for _, m := range a.pluginManager.Manifests() {
			if rel, ok := a.pluginReleases.available[m.ID]; ok {
				if firstID == "" {
					firstID, firstName, firstVer = m.ID, m.Name, rel.Version
				}
				names = append(names, fmt.Sprintf("%s v%s", m.Name, rel.Version))
			}
		}
		if firstID == "" {
			return
		}
		bar := ui.Row(c.Key("global-plugin-update-banner")).FillWidth().Margin(0, 28, 10, 28).Padding(10, 14).Gap(10).
			AlignItems(ui.Center).Radius(12).Background(appleBlue.Alpha(.08)).Border(1, appleBlue.Alpha(.24))
		bar.Children(func() {
			symbol(c, "puzzlepiece.extension", 18, appleBlue)
			label := "发现插件新版本：" + strings.Join(names, "、")
			if a.pluginBusy && a.pluginMessage != "" {
				label = a.pluginMessage
			}
			ui.Text(c, label).Grow(1).MinWidth(0).FontSize(13).FontWeight(500).TextColor(appleInk).SingleLine()
			primaryButton(c.Key("banner-update-plugin"), "更新 "+firstName+" v"+firstVer).Disabled(a.pluginBusy || pState.busy).OnClick(func() {
				a.updatePlugin(firstID, "")
			})
			button(c.Key("banner-dismiss-plugin"), "稍后").OnClick(func() { a.pluginReleases.dismissed = true })
		})
	}
}

func (a *app) playerUpdateControls(c *ui.Context) {
	pluginPageCaption(c, "播放器更新")
	state := &a.playerUpdate
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "当前版本 · "+mygo.App.Version()).Grow(1).FontSize(13).TextColor(appleInk)
		switch {
		case state.installed:
			primaryButton(c, "立即重启").Disabled(a.pluginBusy).OnClick(func() {
				a.shutdown()
				mygo.App.Relaunch()
			})
		case state.available != nil:
			primaryButton(c, "下载并安装 "+state.available.Version).Disabled(state.busy || a.pluginBusy).OnClick(a.installPlayerUpdate)
		case state.latestRelease != nil:
			rel := *state.latestRelease
			primaryButton(c, "下载 v"+rel.Version).OnClick(func() {
				target := rel.DownloadURL
				if target == "" {
					target = rel.PageURL
				}
				_ = mygo.Shell.OpenExternal(target)
			})
		default:
			button(c, "检查更新").Disabled(state.busy || a.pluginBusy).OnClick(a.checkPlayerUpdate)
		}
	})
	if state.message != "" {
		ui.Text(c, state.message).FontSize(12).TextColor(appleMuted).Wrap()
	}
}

func (a *app) checkPlayerUpdate() {
	state := &a.playerUpdate
	if a.win == nil || state.busy || a.pluginBusy || a.pluginUpdating || state.installed {
		return
	}
	state.busy, state.message = true, "正在检查播放器更新…"
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 40*time.Second)
		defer cancel()
		update, err := mygo.Updater.Check(ctx)
		a.win.Update(func() {
			if a.closed {
				return
			}
			state.busy, state.available = false, update
			switch {
			case errors.Is(err, mygo.ErrUpdatesDisabled):
				state.message = "当前版本或安装位置不支持应用内更新。请从 GitHub Releases 安装正式版，并确认安装位置可写。"
			case err != nil && (strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "403")):
				state.message = "读取 GitHub 发布信息失败。私有仓库需要先安装并登录 GitHub CLI，或设置 GH_TOKEN。"
			case err != nil:
				state.message = "检查播放器更新失败 · " + err.Error()
			case update == nil:
				state.message = "已是最新版本。"
			default:
				state.dismissed = false
				state.message = "发现新版本 v" + update.Version + "，点击即可直接下载更新。"
			}
		})
	}()
}

// checkPlayerUpdateOnLaunch looks for a newer release without interrupting the
// user; failures stay silent and the update page still offers a manual check.
func (a *app) checkPlayerUpdateOnLaunch() {
	if a.win == nil || a.closed {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	if mygo.Updater.Enabled() {
		update, err := mygo.Updater.Check(ctx)
		if err == nil && update != nil {
			a.win.Update(func() {
				if a.closed || a.playerUpdate.available != nil || a.playerUpdate.installed {
					return
				}
				a.playerUpdate.available = update
				a.playerUpdate.dismissed = false
				a.playerUpdate.message = "发现新版本 v" + update.Version + "，点击即可直接下载更新。"
			})
			return
		}
	}
	// Fallback when in-app updater is unavailable: check GitHub releases directly.
	releases, err := plugins.ListPlayerReleases(ctx, playerGitHubRepo, 3)
	if err != nil || len(releases) == 0 {
		return
	}
	latest := releases[0]
	current := strings.TrimPrefix(strings.TrimSpace(mygo.App.Version()), "v")
	if current == "" || !isNewerSemver(latest.Version, current) {
		return
	}
	a.win.Update(func() {
		if a.closed || a.playerUpdate.available != nil || a.playerUpdate.installed {
			return
		}
		rel := latest
		a.playerUpdate.latestRelease = &rel
		a.playerUpdate.dismissed = false
		a.playerUpdate.message = "发现新版本 v" + latest.Version + "，点击即可下载。"
	})
}

// checkPluginUpdatesOnLaunch checks every installed plugin that declares or
// saved a GitHub repository, surfacing available updates automatically.
func (a *app) checkPluginUpdatesOnLaunch() {
	if a.win == nil || a.closed || a.pluginManager == nil {
		return
	}
	manifests := a.pluginManager.Manifests()
	if len(manifests) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, m := range manifests {
		id := m.ID
		if a.pluginManager.UpdateSource(id) == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := a.pluginManager.CheckPluginUpdate(ctx, id)
			if err != nil || rel == nil {
				return
			}
			a.win.Update(func() {
				if a.closed {
					return
				}
				if a.pluginReleases.available == nil {
					a.pluginReleases.available = map[string]plugins.ReleaseInfo{}
				}
				a.pluginReleases.available[id] = *rel
				a.pluginReleases.dismissed = false
			})
		}()
	}
	wg.Wait()
}

func isNewerSemver(candidate, current string) bool {
	parse := func(s string) ([3]int, bool) {
		parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(s), "v"), ".")
		if len(parts) != 3 {
			return [3]int{}, false
		}
		var out [3]int
		for i, p := range parts {
			var n int
			if _, err := fmt.Sscanf(p, "%d", &n); err != nil || n < 0 {
				return [3]int{}, false
			}
			out[i] = n
		}
		return out, true
	}
	a, okA := parse(candidate)
	b, okB := parse(current)
	if !okA || !okB {
		return false
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func (a *app) installPlayerUpdate() {
	state := &a.playerUpdate
	if a.win == nil || state.busy || a.pluginBusy || a.pluginUpdating || state.installed || state.available == nil {
		return
	}
	update := state.available
	state.busy, state.message = true, "正在下载播放器更新…"
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
		defer cancel()
		var lastPercent int64 = -1
		err := update.Install(ctx, func(downloaded, total int64) {
			if total <= 0 {
				return
			}
			percent := 100 * downloaded / total
			if percent == lastPercent || (percent%5 != 0 && percent < 100) {
				return
			}
			lastPercent = percent
			a.win.Update(func() {
				if !a.closed && state.busy {
					state.message = fmt.Sprintf("正在下载播放器更新 · %d%%", min(100, percent))
				}
			})
		})
		a.win.Update(func() {
			if a.closed {
				return
			}
			state.busy = false
			if err != nil {
				state.message = "安装播放器更新失败 · " + err.Error()
				return
			}
			state.installed = true
			state.dismissed = false
			state.message = "更新已准备好，重启播放器后生效。"
		})
	}()
}
