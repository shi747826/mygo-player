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
	showHistory   bool
	historyBusy   bool
	historyErr    string
	releases      []plugins.ReleaseInfo
}

type pluginReleasesState struct {
	available   map[string]plugins.ReleaseInfo
	dismissed   bool
	history     map[string][]plugins.ReleaseInfo
	historyBusy map[string]bool
	historyErr  map[string]string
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
				text = "播放器新版本已准备就绪，重启后生效。"
			case pState.busy && pState.message != "":
				text = pState.message
			case pState.available != nil:
				text = "发现播放器新版本 v" + pState.available.Version + "，点击即可直接更新。"
			case pState.latestRelease != nil:
				text = "发现播放器新版本 v" + pState.latestRelease.Version + "。"
			}
			ui.Text(c, text).Grow(1).MinWidth(0).FontSize(13).FontWeight(500).TextColor(appleInk).SingleLine()
			switch {
			case pState.installed:
				primaryButton(c.Key("banner-relaunch"), "立即重启").Disabled(a.pluginBusy).OnClick(func() {
					a.shutdown()
					mygo.App.Relaunch()
				})
			case pState.available != nil:
				primaryButton(c.Key("banner-install-player"), "立即下载更新").Disabled(pState.busy || a.pluginBusy).OnClick(a.installPlayerUpdate)
			case pState.latestRelease != nil:
				rel := *pState.latestRelease
				primaryButton(c.Key("banner-download-player"), "前往下载").OnClick(func() {
					target := rel.DownloadURL
					if target == "" {
						target = rel.PageURL
					}
					_ = mygo.Shell.OpenExternal(target)
				})
			}
			button(c.Key("banner-player-history"), "历史版本").OnClick(func() {
				a.playerUpdate.showHistory = true
				a.loadPlayerReleases()
				if a.page != "插件" {
					a.navigate("插件", "")
				}
			})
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
			button(c.Key("banner-open-plugins"), "查看版本").OnClick(func() {
				if a.page != "插件" {
					a.navigate("插件", "")
				}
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
		default:
			button(c, "检查更新").Disabled(state.busy || a.pluginBusy).OnClick(a.checkPlayerUpdate)
		}
		historyLabel := "历史版本"
		if state.showHistory {
			historyLabel = "收起版本"
		}
		button(c.Key("toggle-player-history"), historyLabel).OnClick(func() {
			state.showHistory = !state.showHistory
			if state.showHistory && len(state.releases) == 0 && !state.historyBusy {
				a.loadPlayerReleases()
			}
		})
	})
	if state.message != "" {
		ui.Text(c, state.message).FontSize(12).TextColor(appleMuted).Wrap()
	}
	if state.showHistory {
		a.playerReleasesList(c)
	}
}

func (a *app) playerReleasesList(c *ui.Context) {
	state := &a.playerUpdate
	card := ui.Column(c.Key("player-release-history")).FillWidth().Margin(4, 0, 8, 0).Radius(14).
		Background(appleSurface).Border(1, appleHairline).Dividers(1, appleHairline)
	glassCard(card)
	card.Children(func() {
		if state.historyBusy {
			ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c)
				ui.Text(c, "正在读取 GitHub 历史版本…").FontSize(12).TextColor(appleMuted)
			})
			return
		}
		if state.historyErr != "" {
			ui.Row(c).Padding(12, 16).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, state.historyErr).Grow(1).MinWidth(0).FontSize(12).TextColor(appleMuted).Wrap()
				button(c.Key("retry-player-history"), "重试").OnClick(a.loadPlayerReleases)
			})
			return
		}
		if len(state.releases) == 0 {
			ui.Text(c, "暂无可显示的历史版本").Padding(12, 16).FontSize(12).TextColor(appleMuted)
			return
		}
		currentVer := strings.TrimPrefix(strings.TrimSpace(mygo.App.Version()), "v")
		for _, item := range state.releases {
			rel := item
			isCurrent := rel.Version == currentVer
			ui.Row(c.Key("player-rel-"+rel.Tag)).FillWidth().Padding(10, 16).Gap(10).AlignItems(ui.Center).Children(func() {
				label := "v" + rel.Version
				if rel.IsLatest {
					label += " · 最新"
				}
				if isCurrent {
					label += " · 当前"
				}
				if rel.PublishedAt != "" {
					label += " · " + rel.PublishedAt
				}
				color := appleInk
				if isCurrent {
					color = appleBlue
				}
				ui.Text(c, label).Grow(1).MinWidth(0).FontSize(12.5).TextColor(color).SingleLine()
				switch {
				case isCurrent:
					ui.Text(c, "已安装").FontSize(12).TextColor(appleMuted)
				case rel.IsLatest && state.available != nil && state.available.Version == rel.Version:
					primaryButton(c.Key("install-rel-"+rel.Tag), "应用内更新").Disabled(state.busy || a.pluginBusy).OnClick(a.installPlayerUpdate)
				default:
					button(c.Key("download-rel-"+rel.Tag), "下载此版本").OnClick(func() {
						target := rel.DownloadURL
						if target == "" {
							target = rel.PageURL
						}
						_ = mygo.Shell.OpenExternal(target)
					})
				}
			})
		}
	})
}

func (a *app) loadPlayerReleases() {
	state := &a.playerUpdate
	if a.win == nil || a.closed || state.historyBusy {
		return
	}
	state.historyBusy = true
	state.historyErr = ""
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 25*time.Second)
		defer cancel()
		releases, err := plugins.ListPlayerReleases(ctx, playerGitHubRepo, 12)
		a.win.Update(func() {
			if a.closed {
				return
			}
			state.historyBusy = false
			if err != nil {
				state.historyErr = "读取历史版本失败 · " + err.Error()
				return
			}
			state.releases = releases
		})
	}()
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
				state.message = "当前版本或安装位置不支持应用内更新。可展开「历史版本」直接下载正式版安装包。"
			case err != nil && (strings.Contains(err.Error(), "404") || strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), "403")):
				state.message = "读取 GitHub 发布信息失败。私有仓库需要先安装并登录 GitHub CLI，或设置 GH_TOKEN。"
			case err != nil:
				state.message = "检查播放器更新失败 · " + err.Error()
			case update == nil:
				state.message = "已是最新版本。"
			default:
				state.dismissed = false
				state.message = "有新版本可安装。"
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
				a.playerUpdate.message = "发现新版本 " + update.Version + "，可在这里更新。"
			})
			return
		}
	}
	// Fallback: check GitHub releases directly so users are still notified of
	// newer releases even when in-app updater is unavailable.
	releases, err := plugins.ListPlayerReleases(ctx, playerGitHubRepo, 5)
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
		a.playerUpdate.releases = releases
		a.playerUpdate.dismissed = false
		a.playerUpdate.message = "发现新版本 v" + latest.Version + "，可点击下载安装。"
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

func (a *app) loadPluginReleases(id string) {
	if a.win == nil || a.closed || a.pluginManager == nil {
		return
	}
	if a.pluginManager.UpdateSource(id) == "" {
		return
	}
	if a.pluginReleases.historyBusy == nil {
		a.pluginReleases.historyBusy = map[string]bool{}
	}
	if a.pluginReleases.historyBusy[id] {
		return
	}
	a.pluginReleases.historyBusy[id] = true
	if a.pluginReleases.historyErr != nil {
		delete(a.pluginReleases.historyErr, id)
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 25*time.Second)
		defer cancel()
		releases, err := a.pluginManager.ListPluginReleases(ctx, id, 12)
		a.win.Update(func() {
			if a.closed {
				return
			}
			a.pluginReleases.historyBusy[id] = false
			if err != nil {
				if a.pluginReleases.historyErr == nil {
					a.pluginReleases.historyErr = map[string]string{}
				}
				a.pluginReleases.historyErr[id] = "读取插件历史版本失败 · " + err.Error()
				return
			}
			if a.pluginReleases.history == nil {
				a.pluginReleases.history = map[string][]plugins.ReleaseInfo{}
			}
			a.pluginReleases.history[id] = releases
		})
	}()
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
