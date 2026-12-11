// SPDX-License-Identifier: AGPL-3.0-only
// Settings layout follows egoist/mygo-music; adapted for executable video plugins.
package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// pluginSettingsView renders a minimal plugin list with enable/disable switches.
// Adding a new plugin package is tucked behind a compact toggle so the page stays clean.
func (a *app) pluginSettingsView(c *ui.Context) {
	page := ui.Scroll(c.Key("plugin-settings-page")).Grow(1).FillWidth().MinHeight(0).
		Padding(12, 28, 32, 28).Gap(12).Background(appleSurface)
	if liquidGlass() {
		page.Background(ui.Transparent)
	}
	page.Children(func() {
		if a.pluginManager == nil {
			ui.Text(c, "插件暂不可用").FontSize(13.5).FontWeight(500).TextColor(appleInk)
			ui.Text(c, "重新打开应用后再试。").FontSize(12).TextColor(appleMuted)
			return
		}

		if a.pluginMessage != "" {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(10).
				Background(appleBlue.Alpha(.08)).Border(1, appleBlue.Alpha(.2)).Children(func() {
				ui.Text(c, a.pluginMessage).Grow(1).MinWidth(0).FontSize(12.5).TextColor(appleInk).Wrap()
				if a.pluginBusy && a.pluginInstallCancel != nil {
					cancelLabel := "取消安装"
					if a.pluginUpdating {
						cancelLabel = "取消更新"
					}
					button(c.Key("cancel-plugin-task"), cancelLabel).OnClick(a.cancelPluginInstall)
				}
			})
		}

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
							if pending, hasUpdate := a.pluginReleases.available[m.ID]; hasUpdate {
								sub += " · 有新版本 v" + pending.Version
								subColor = appleBlue
							} else if selected {
								sub += " · 使用中"
								subColor = appleBlue
							}
							ui.Text(c, sub).FontSize(12).TextColor(subColor).MaxLines(1)
						})
						ui.Row(c).Gap(10).Shrink(0).AlignItems(ui.Center).Children(func() {
							if pending, hasUpdate := a.pluginReleases.available[m.ID]; hasUpdate {
								primaryButton(c.Key("quick-update-plugin-"+m.ID), "更新 v"+pending.Version).Disabled(a.pluginBusy).OnClick(func() {
									a.updatePlugin(m.ID, "")
								})
							}
							if enabled && !selected {
								button(c.Key("use-plugin-"+m.ID), "使用").Disabled(a.pluginBusy).OnClick(func() { a.chooseSource(m.ID) })
							}
							on := enabled
							sw := ui.Switch(c.Key("switch-plugin-"+m.ID), &on).Disabled(a.pluginBusy)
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
			button(c.Key("toggle-install-plugin"), addLabel).Disabled(a.pluginBusy).OnClick(func() {
				a.showPluginInstall = !a.showPluginInstall
			})
			ui.Spacer(c)
			button(c.Key("reload-plugins"), "刷新").Disabled(a.pluginBusy).OnClick(a.reloadPlugins)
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
					primaryButton(c.Key("install-plugin"), "安装").Disabled(a.pluginBusy || strings.TrimSpace(a.pluginPath) == "").OnClick(func() {
						a.installPlugin(strings.TrimSpace(a.pluginPath))
					})
				})
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					button(c.Key("pick-plugin-zip"), "选择 ZIP…").Disabled(a.pluginBusy).OnClick(func() { a.choosePluginPackage(false) })
					button(c.Key("pick-plugin-folder"), "选择文件夹…").Disabled(a.pluginBusy).OnClick(func() { a.choosePluginPackage(true) })
				})
			})
		}
	})
}
