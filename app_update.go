package main

import (
	"context"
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
	available         *mygo.Update
	latestRelease     *plugins.ReleaseInfo
	busy              bool
	progress          int
	installed         bool
	showRestartDialog bool
	errMessage        string
}

type pluginReleasesState struct {
	available map[string]plugins.ReleaseInfo
}

func (a *app) hasPlayerUpdate() bool {
	return a.playerUpdate.available != nil || a.playerUpdate.latestRelease != nil || a.playerUpdate.busy || a.playerUpdate.installed
}

func (a *app) hasPluginUpdate() bool {
	return len(a.pluginReleases.available) > 0
}

func (a *app) pendingPlayerVersion() string {
	if a.playerUpdate.available != nil {
		return strings.TrimPrefix(strings.TrimSpace(a.playerUpdate.available.Version), "v")
	}
	if a.playerUpdate.latestRelease != nil {
		return strings.TrimPrefix(strings.TrimSpace(a.playerUpdate.latestRelease.Version), "v")
	}
	return ""
}

// topRightUpdateControl renders the compact update button in the top-right
// corner. Clicking it starts downloading immediately and turns the same-sized
// pill into a softer-tinted percentage indicator.
func (a *app) topRightUpdateControl(c *ui.Context) {
	state := &a.playerUpdate
	if !a.hasPlayerUpdate() {
		return
	}
	const (
		pillWidth  float32 = 56
		pillHeight float32 = 26
		pillRadius float32 = 13
	)
	switch {
	case state.installed:
		btn := primaryButton(c.Key("top-right-relaunch"), "重启更新").Height(pillHeight).Padding(0, 12).Radius(pillRadius).FontSize(12)
		btn.OnClick(func() { state.showRestartDialog = true })
	case state.busy:
		pct := min(100, max(0, state.progress))
		pill := ui.Row(c.Key("top-right-update-progress")).Width(pillWidth).Height(pillHeight).Radius(pillRadius).
			Center().Background(appleBlue.Alpha(.55))
		pill.Children(func() {
			ui.Text(c, fmt.Sprintf("%d%%", pct)).FontSize(12).FontWeight(500).TextColor(ui.Hex("#ffffff")).SingleLine()
		})
	default:
		btn := primaryButton(c.Key("top-right-update"), "更新").Width(pillWidth).Height(pillHeight).Padding(0, 0).Radius(pillRadius).FontSize(12)
		btn.OnClick(a.startPlayerUpdate)
	}
}

func (a *app) canStartPlayerUpdate() bool {
	state := &a.playerUpdate
	return (state.available != nil || state.latestRelease != nil || a.playerUpdateRunner != nil) && !state.busy && !state.installed
}

func (a *app) startPlayerUpdate() {
	state := &a.playerUpdate
	if state.busy {
		return
	}
	state.errMessage = ""
	if state.available != nil || a.playerUpdateRunner != nil {
		a.installPlayerUpdate()
		return
	}
	if state.latestRelease != nil {
		target := state.latestRelease.DownloadURL
		if target == "" {
			target = state.latestRelease.PageURL
		}
		_ = mygo.Shell.OpenExternal(target)
	}
}

// playerUpdateModals renders the restart prompt once download reaches 100%,
// or an error alert if an in-app update fails.
func (a *app) playerUpdateModals(c *ui.Context) {
	state := &a.playerUpdate
	if !state.showRestartDialog && state.errMessage == "" {
		return
	}
	overlay := ui.Box(c.Key("update-modal-overlay")).Absolute().Top(0).Bottom(0).Left(0).Right(0).
		ZIndex(50).Background(ui.RGBA(0, 0, 0, .42)).Center()
	overlay.Children(func() {
		card := ui.Column(c.Key("update-modal-card")).Width(380).MaxWidth(420).Padding(22, 24).Gap(14).
			Radius(16).Background(appleSurface).Border(1, appleHairline).Shadow(0, 18, 48, -8, ui.RGBA(0, 0, 0, .32))
		glassPane(card, .92)
		card.Children(func() {
			if state.showRestartDialog {
				ui.Text(c, "更新已准备就绪").FontSize(17).FontWeight(600).TextColor(appleInk)
				ver := a.pendingPlayerVersion()
				desc := "新版本已下载完成，重启应用即可完成更新替换。"
				if ver != "" {
					desc = fmt.Sprintf("新版本 v%s 已下载完成，重启应用即可完成更新替换。", ver)
				}
				ui.Text(c, desc).FontSize(13).TextColor(appleMuted).LineHeight(1.5).Wrap()
				relaunchBlocked := a.hasPendingPluginWork()
				if relaunchBlocked {
					ui.Row(c.Key("restart-dialog-plugin-wait")).FillWidth().Gap(8).AlignItems(ui.Center).
						Padding(8, 10).Radius(8).Background(appleBlue.Alpha(.08)).Border(1, appleBlue.Alpha(.2)).Children(func() {
						ui.Spinner(c)
						ui.Text(c, "当前有插件正在更新，等待插件更新完成后即可重启").
							Grow(1).MinWidth(0).FontSize(12).TextColor(appleBlue).Wrap()
					})
				}
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Margin(6, 0, 0, 0).Children(func() {
					button(c.Key("restart-dialog-later"), "稍后").OnClick(func() {
						state.showRestartDialog = false
					})
					primaryButton(c.Key("restart-dialog-confirm"), "重启更新").Disabled(relaunchBlocked).OnClick(func() {
						if a.hasPendingPluginWork() {
							return
						}
						state.showRestartDialog = false
						if a.relaunchFunc != nil {
							a.relaunchFunc()
							return
						}
						a.shutdown()
						mygo.App.Relaunch()
					})
				})
				return
			}

			ui.Text(c, "更新失败").FontSize(17).FontWeight(600).TextColor(appleInk)
			ui.Text(c, state.errMessage).FontSize(13).TextColor(appleMuted).LineHeight(1.5).Wrap()
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Margin(4, 0, 0, 0).Children(func() {
				button(c.Key("update-err-close"), "关闭").OnClick(func() {
					state.errMessage = ""
				})
				primaryButton(c.Key("update-err-retry"), "重试").Disabled(state.busy).OnClick(a.startPlayerUpdate)
			})
		})
	})
}

const playerUpdatePollInterval = 60 * time.Second

// watchPlayerUpdates checks immediately on launch and then polls GitHub every
// minute using a zero-quota HEAD redirect probe so running desktop clients
// surface the top-right "更新" button within ~1 minute of a new release.
func (a *app) watchPlayerUpdates() {
	if a.win == nil || a.closed {
		return
	}
	a.checkPlayerUpdateOnLaunch()

	ticker := time.NewTicker(playerUpdatePollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
			if a.closed {
				return
			}
			// Skip polling once an update is already detected, downloading, or installed.
			alreadyHandled := false
			done := make(chan struct{})
			a.win.Update(func() {
				alreadyHandled = a.closed || a.hasPlayerUpdate()
				close(done)
			})
			select {
			case <-done:
			case <-a.ctx.Done():
				return
			}
			if alreadyHandled {
				continue
			}

			current := strings.TrimPrefix(strings.TrimSpace(mygo.App.Version()), "v")
			if current == "" {
				continue
			}
			probeCtx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
			latestVer, err := plugins.ProbeLatestPlayerVersion(probeCtx, playerGitHubRepo)
			cancel()
			if err != nil || !isNewerSemver(latestVer, current) {
				continue
			}
			// A newer release was published; fetch the signed update manifest now.
			a.checkPlayerUpdateOnLaunch()
		}
	}
}

// checkPlayerUpdateOnLaunch looks for a newer release without interrupting the
// user; when found, the top-right "更新" button appears automatically.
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
				a.win.Invalidate()
			})
			return
		}
	}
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
		a.win.Invalidate()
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
			})
		}()
	}
	wg.Wait()
}

// checkAllUpdatesManual checks both the desktop player and all installed plugins,
// surfacing explicit feedback ("已是最新" or found updates) in the plugin page banner.
func (a *app) checkAllUpdatesManual() {
	if a.win == nil || a.closed || a.checkingAllUpdates || a.pluginBusy {
		return
	}
	a.checkingAllUpdates = true
	a.pluginErrStage = ""
	a.pluginFailedAction = nil
	a.pluginMessage = "正在检查主程序与插件更新…"
	go func() {
		a.checkPlayerUpdateOnLaunch()
		a.checkPluginUpdatesOnLaunch()
		a.win.Update(func() {
			if a.closed {
				return
			}
			a.checkingAllUpdates = false
			hasApp := a.hasPlayerUpdate()
			pluginCount := len(a.pluginReleases.available)
			switch {
			case hasApp && pluginCount > 0:
				a.pluginMessage = fmt.Sprintf("发现主程序新版本及 %d 个插件更新", pluginCount)
			case hasApp:
				ver := a.pendingPlayerVersion()
				if ver != "" {
					a.pluginMessage = "发现主程序新版本 v" + ver + "，请点击右上角「更新」"
				} else {
					a.pluginMessage = "发现主程序新版本，请点击右上角「更新」"
				}
			case pluginCount > 0:
				a.pluginMessage = fmt.Sprintf("发现 %d 个插件有新版本可更新", pluginCount)
			default:
				a.pluginMessage = "主程序与全部插件均已是最新"
			}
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
	if (a.win == nil && a.playerUpdateRunner == nil) || state.busy || state.installed || (state.available == nil && a.playerUpdateRunner == nil) {
		return
	}
	update := state.available
	runner := a.playerUpdateRunner
	state.busy = true
	state.progress = 0
	state.errMessage = ""
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
		defer cancel()
		var lastPercent int64 = -1
		onProgress := func(downloaded, total int64) {
			if total <= 0 {
				return
			}
			percent := min(100, 100*downloaded/total)
			if percent == lastPercent {
				return
			}
			lastPercent = percent
			a.runOnUI(func() {
				if !a.closed && state.busy {
					state.progress = int(percent)
				}
			})
		}
		var err error
		if runner != nil {
			err = runner(ctx, onProgress)
		} else {
			err = update.Install(ctx, onProgress)
		}
		a.runOnUI(func() {
			if a.closed {
				return
			}
			state.busy = false
			if err != nil {
				state.errMessage = err.Error()
				return
			}
			state.progress = 100
			state.installed = true
			state.showRestartDialog = true
		})
	}()
}
