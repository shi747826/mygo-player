// SPDX-License-Identifier: AGPL-3.0-only
// Settings layout follows egoist/mygo-music; adapted for executable video plugins.
package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// pluginSettingsView renders a minimal plugin list with enable/disable switches.
// Status/error banners stay pinned above the scroll container so progress and
// failure actions are never scrolled out of view.
func (a *app) pluginSettingsView(c *ui.Context) {
	root := ui.Column(c.Key("plugin-settings-root")).Grow(1).FillWidth().MinHeight(0).Background(appleSurface)
	if liquidGlass() {
		root.Background(ui.Transparent)
	}
	root.Children(func() {
		if a.pluginManager == nil {
			ui.Column(c).Padding(12, 28, 32, 28).Gap(6).Children(func() {
				ui.Text(c, "插件暂不可用").FontSize(13.5).FontWeight(500).TextColor(appleInk)
				ui.Text(c, "重新打开应用后再试。").FontSize(12).TextColor(appleMuted)
			})
			return
		}

		// Fixed top status / error banner (always visible outside ui.Scroll).
		if a.playerUpdate.busy {
			pct := min(100, max(0, a.playerUpdate.progress))
			ui.Box(c.Key("plugin-player-update-banner")).FillWidth().Padding(12, 28, 0, 28).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(10).
					Background(appleBlue.Alpha(.08)).Border(1, appleBlue.Alpha(.2)).Children(func() {
					ui.Spinner(c)
					ui.Text(c, fmt.Sprintf("主程序正在更新（%d%%），请等待完成后再更新插件", pct)).
						Grow(1).MinWidth(0).FontSize(12.5).TextColor(appleInk).Wrap()
				})
			})
		} else if a.pluginMessage != "" {
			isErr := a.pluginErrStage != ""
			bg := appleBlue.Alpha(.08)
			border := appleBlue.Alpha(.2)
			if isErr {
				bg = ui.RGBA(255, 59, 48, .09)
				border = ui.RGBA(255, 59, 48, .28)
			}
			ui.Box(c.Key("plugin-status-banner")).FillWidth().Padding(12, 28, 0, 28).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(10).
					Background(bg).Border(1, border).Children(func() {
					if a.pluginBusy {
						ui.Spinner(c)
					}
					ui.Text(c, a.pluginMessage).Grow(1).MinWidth(0).FontSize(12.5).TextColor(appleInk).Wrap()
					if a.pluginBusy && a.pluginInstallCancel != nil {
						cancelLabel := "取消安装"
						if a.pluginUpdating {
							cancelLabel = "取消更新"
						}
						button(c.Key("cancel-plugin-task"), cancelLabel).OnClick(a.cancelPluginInstall)
					} else if !a.pluginBusy && a.pluginFailedAction != nil {
						retry := a.pluginFailedAction
						primaryButton(c.Key("retry-plugin-task"), "重试").OnClick(retry)
						button(c.Key("dismiss-plugin-error"), "关闭").OnClick(func() {
							a.pluginMessage = ""
							a.pluginErrStage = ""
							a.pluginFailedAction = nil
						})
					}
				})
			})
		}

		controlsDisabled := a.pluginBusy || a.playerUpdate.busy

		page := ui.Scroll(c.Key("plugin-settings-page")).Grow(1).FillWidth().MinHeight(0).
			Padding(12, 28, 32, 28).Gap(12).Background(ui.Transparent)
		page.Children(func() {
			manifests := a.pluginManager.Manifests()
			list := ui.Column(c).FillWidth().Radius(18).Background(appleSurface).
				Border(1, appleHairline).Dividers(1, appleHairline)
			glassCard(list)
			list.Children(func() {
				if len(manifests) == 0 {
					ui.Text(c, "暂无已安装插件").Padding(18, 16).FontSize(13).TextColor(appleMuted)
				}
				for _, entry := range manifests {
					m := entry
					enabled := a.pluginManager.Enabled(m.ID)
					selected := enabled && a.source == m.ID
					updatingThis := a.pluginBusy && a.pluginUpdating && a.pluginUpdatingID == m.ID
					ui.Column(c.Key("plugin-row-" + m.ID)).FillWidth().Children(func() {
						ui.Row(c).FillWidth().Padding(14, 16).Gap(12).AlignItems(ui.Center).MinHeight(64).Children(func() {
							tint := appleMuted
							if enabled {
								tint = appleBlue
							}
							ui.Box(c).Size(34, 34).Shrink(0).Radius(9).Background(appleCanvas).Center().Children(func() {
								symbol(c, "film", 18, tint)
							})
							ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3).Children(func() {
								ui.Text(c, m.Name).FontSize(14).FontWeight(500).TextColor(appleInk).MaxLines(1)
								sub := fmt.Sprintf("v%s", m.Version)
								subColor := appleMuted
								if updatingThis {
									sub += " · 正在更新"
									subColor = appleBlue
								} else if pending, hasUpdate := a.pluginReleases.available[m.ID]; hasUpdate {
									sub += " · 有新版本 v" + pending.Version
									subColor = appleBlue
								} else if selected {
									sub += " · 使用中"
									subColor = appleBlue
								}
								ui.Text(c, sub).FontSize(12).TextColor(subColor).MaxLines(1)
							})
							ui.Row(c).Gap(10).Shrink(0).AlignItems(ui.Center).Children(func() {
								if updatingThis {
									ui.Row(c.Key("inline-update-progress-"+m.ID)).Gap(6).AlignItems(ui.Center).
										Padding(6, 10).Radius(8).Background(appleBlue.Alpha(.10)).Border(1, appleBlue.Alpha(.22)).Children(func() {
										ui.Spinner(c)
										ui.Text(c, a.pluginInlineProgressText()).FontSize(12).FontWeight(500).TextColor(appleBlue).SingleLine()
									})
									if a.pluginInstallCancel != nil {
										button(c.Key("inline-cancel-plugin-"+m.ID), "取消").OnClick(a.cancelPluginInstall)
									}
								} else if pending, hasUpdate := a.pluginReleases.available[m.ID]; hasUpdate {
									primaryButton(c.Key("quick-update-plugin-"+m.ID), "更新 v"+pending.Version).Disabled(controlsDisabled).OnClick(func() {
										a.updatePlugin(m.ID, "")
									})
								}
								if enabled && !selected {
									button(c.Key("use-plugin-"+m.ID), "使用").Disabled(controlsDisabled).OnClick(func() { a.chooseSource(m.ID) })
								}
								on := enabled
								sw := ui.Switch(c.Key("switch-plugin-"+m.ID), &on).Disabled(controlsDisabled)
								if sw.Changed() {
									a.setPluginEnabled(m.ID, on)
								}
							})
						})
					})
				}
			})

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Margin(4, 2, 0, 2).Children(func() {
				addLabel := "安装插件…"
				if a.showPluginInstall {
					addLabel = "收起"
				}
				button(c.Key("toggle-install-plugin"), addLabel).Disabled(controlsDisabled).OnClick(func() {
					a.showPluginInstall = !a.showPluginInstall
				})
				proxyLabel := "代理设置…"
				if a.showProxySettings {
					proxyLabel = "收起代理"
				} else if a.manualProxy != "" {
					proxyLabel = "代理已启用"
				}
				button(c.Key("toggle-proxy-settings"), proxyLabel).Disabled(controlsDisabled).OnClick(func() {
					a.showProxySettings = !a.showProxySettings
				})
				ui.Spacer(c)
				button(c.Key("reload-plugins"), "刷新").Disabled(controlsDisabled).OnClick(a.reloadPlugins)
			})

			if a.showPluginInstall {
				box := ui.Column(c.Key("plugin-install-drawer")).FillWidth().Padding(14, 16).Gap(10).
					Radius(14).Background(appleSurface).Border(1, appleHairline)
				glassCard(box)
				box.Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						input := ui.TextInput(c.Key("plugin-package-path"), &a.pluginPath).Grow(1).MinWidth(0).
							Placeholder("粘贴 GitHub 仓库或 Release 链接").Label("GitHub 链接")
						if liquidGlass() {
							input.Background(ui.RGBA(255, 255, 255, .12)).Radius(14)
						}
						primaryButton(c.Key("install-plugin"), "安装").Disabled(controlsDisabled || strings.TrimSpace(a.pluginPath) == "").OnClick(func() {
							a.installPlugin(strings.TrimSpace(a.pluginPath))
						})
					})
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						button(c.Key("pick-plugin-zip"), "选择 ZIP…").Disabled(controlsDisabled).OnClick(func() { a.choosePluginPackage(false) })
						button(c.Key("pick-plugin-folder"), "选择文件夹…").Disabled(controlsDisabled).OnClick(func() { a.choosePluginPackage(true) })
					})
				})
			}

			if a.showProxySettings {
				box := ui.Column(c.Key("proxy-settings-drawer")).FillWidth().Padding(14, 16).Gap(8).
					Radius(14).Background(appleSurface).Border(1, appleHairline)
				glassCard(box)
				box.Children(func() {
					ui.Text(c, "手动代理（优先于系统代理，留空则跟随系统代理）").FontSize(12).TextColor(appleMuted)
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						input := ui.TextInput(c.Key("manual-proxy-input"), &a.proxyInput).Grow(1).MinWidth(0).
							Placeholder("例如 http://127.0.0.1:7897 或 socks5://127.0.0.1:1080").Label("代理地址")
						if liquidGlass() {
							input.Background(ui.RGBA(255, 255, 255, .12)).Radius(14)
						}
						primaryButton(c.Key("save-manual-proxy"), "保存").Disabled(controlsDisabled).OnClick(a.applyManualProxyInput)
						if a.manualProxy != "" || strings.TrimSpace(a.proxyInput) != "" {
							button(c.Key("clear-manual-proxy"), "清除").Disabled(controlsDisabled).OnClick(func() {
								a.proxyInput = ""
								a.applyManualProxyInput()
							})
						}
					})
				})
			}
		})
	})
}
