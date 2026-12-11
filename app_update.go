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
	showConfirmDialog bool
	showRestartDialog bool
	notesBusy         bool
	notes             string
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

// topRightUpdateControl renders the compact update button or progress pill in
// the top-right corner of the app window whenever a newer player version exists.
func (a *app) topRightUpdateControl(c *ui.Context) {
	state := &a.playerUpdate
	if !a.hasPlayerUpdate() {
		return
	}
	switch {
	case state.installed:
		btn := primaryButton(c.Key("top-right-relaunch"), "重启更新").Height(26).Padding(0, 12).Radius(13).FontSize(12)
		btn.OnClick(func() { state.showRestartDialog = true })
	case state.busy:
		pct := min(100, max(0, state.progress))
		const barWidth float32 = 88
		fillWidth := barWidth * float32(pct) / 100
		if fillWidth < 6 && pct > 0 {
			fillWidth = 6
		}
		pill := ui.Box(c.Key("top-right-update-progress")).Width(barWidth).Height(26).Radius(13).
			Background(appleBlue.Alpha(.16)).Border(1, appleBlue.Alpha(.35))
		pill.Children(func() {
			if pct > 0 {
				ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Width(fillWidth).Radius(13).Background(appleBlue.Alpha(.78))
			}
			textColor := appleInk
			if pct >= 55 {
				textColor = ui.Hex("#ffffff")
			}
			ui.Row(c).Fill().Center().Children(func() {
				ui.Text(c, fmt.Sprintf("%d%%", pct)).FontSize(11.5).FontWeight(600).TextColor(textColor).SingleLine()
			})
		})
	default:
		btn := primaryButton(c.Key("top-right-update"), "更新").Height(26).Padding(0, 12).Radius(13).FontSize(12)
		btn.OnClick(a.openPlayerUpdateDialog)
	}
}

func (a *app) openPlayerUpdateDialog() {
	state := &a.playerUpdate
	state.showConfirmDialog = true
	state.errMessage = ""
	if state.notes != "" || state.notesBusy {
		return
	}
	if state.available != nil && strings.TrimSpace(state.available.Notes) != "" {
		state.notes = strings.TrimSpace(state.available.Notes)
		return
	}
	if state.latestRelease != nil && strings.TrimSpace(state.latestRelease.Notes) != "" {
		state.notes = strings.TrimSpace(state.latestRelease.Notes)
		return
	}
	ver := a.pendingPlayerVersion()
	if ver == "" || a.win == nil {
		state.notes = "包含稳定性与播放体验优化。"
		return
	}
	state.notesBusy = true
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		defer cancel()
		notes, _ := plugins.FetchReleaseNotes(ctx, playerGitHubRepo, "v"+ver)
		a.win.Update(func() {
			if a.closed {
				return
			}
			state.notesBusy = false
			if strings.TrimSpace(notes) != "" {
				state.notes = strings.TrimSpace(notes)
			} else {
				state.notes = "包含稳定性与播放体验优化。"
			}
		})
	}()
}

// playerUpdateModals renders centered modal dialogs for:
// 1) viewing release notes & confirming download;
// 2) prompting to relaunch once the download hits 100%.
func (a *app) playerUpdateModals(c *ui.Context) {
	state := &a.playerUpdate
	if !state.showConfirmDialog && !state.showRestartDialog {
		return
	}
	overlay := ui.Box(c.Key("update-modal-overlay")).Absolute().Top(0).Bottom(0).Left(0).Right(0).
		ZIndex(50).Background(ui.RGBA(0, 0, 0, .42)).Center()
	overlay.Children(func() {
		card := ui.Column(c.Key("update-modal-card")).Width(420).MaxWidth(460).Padding(22, 24).Gap(14).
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
				ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Margin(6, 0, 0, 0).Children(func() {
					button(c.Key("restart-dialog-later"), "稍后").OnClick(func() {
						state.showRestartDialog = false
					})
					primaryButton(c.Key("restart-dialog-confirm"), "重启更新").Disabled(a.pluginBusy).OnClick(func() {
						state.showRestartDialog = false
						a.shutdown()
						mygo.App.Relaunch()
					})
				})
				return
			}

			ver := a.pendingPlayerVersion()
			title := "发现新版本"
			if ver != "" {
				title = "发现新版本 v" + ver
			}
			ui.Text(c, title).FontSize(17).FontWeight(600).TextColor(appleInk)

			notesBox := ui.Scroll(c.Key("update-notes-scroll")).FillWidth().MaxHeight(220).Padding(12).Radius(10).
				Background(appleCanvas).Border(1, appleHairline)
			notesBox.Children(func() {
				if state.notesBusy {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Spinner(c)
						ui.Text(c, "正在读取更新内容…").FontSize(12.5).TextColor(appleMuted)
					})
				} else {
					body := state.notes
					if strings.TrimSpace(body) == "" {
						body = "包含稳定性与播放体验优化。"
					}
					ui.Text(c, body).FontSize(12.5).TextColor(appleInk).LineHeight(1.55).Wrap()
				}
			})

			if state.errMessage != "" {
				ui.Text(c, state.errMessage).FontSize(12).TextColor(appleBlue).Wrap()
			}

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Margin(4, 0, 0, 0).Children(func() {
				button(c.Key("update-dialog-cancel"), "取消").OnClick(func() {
					state.showConfirmDialog = false
				})
				primaryButton(c.Key("update-dialog-confirm"), "确定").Disabled(state.busy || a.pluginBusy).OnClick(func() {
					state.showConfirmDialog = false
					if state.available != nil {
						a.installPlayerUpdate()
					} else if state.latestRelease != nil {
						target := state.latestRelease.DownloadURL
						if target == "" {
							target = state.latestRelease.PageURL
						}
						_ = mygo.Shell.OpenExternal(target)
					}
				})
			})
		})
	})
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
				if strings.TrimSpace(update.Notes) != "" {
					a.playerUpdate.notes = strings.TrimSpace(update.Notes)
				}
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
		if strings.TrimSpace(latest.Notes) != "" {
			a.playerUpdate.notes = strings.TrimSpace(latest.Notes)
		}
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
	state.busy = true
	state.progress = 0
	state.errMessage = ""
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
		defer cancel()
		var lastPercent int64 = -1
		err := update.Install(ctx, func(downloaded, total int64) {
			if total <= 0 {
				return
			}
			percent := min(100, 100*downloaded/total)
			if percent == lastPercent {
				return
			}
			lastPercent = percent
			a.win.Update(func() {
				if !a.closed && state.busy {
					state.progress = int(percent)
				}
			})
		})
		a.win.Update(func() {
			if a.closed {
				return
			}
			state.busy = false
			if err != nil {
				state.errMessage = "下载更新失败 · " + err.Error()
				state.showConfirmDialog = true
				return
			}
			state.progress = 100
			state.installed = true
			state.showRestartDialog = true
		})
	}()
}
