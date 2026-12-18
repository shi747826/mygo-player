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

		// Fixed top status / error / update-all banners (always visible outside ui.Scroll).
		pendingPluginIDs := a.pendingPluginUpdateIDs()
		canUpdatePlayer := a.canStartPlayerUpdate()
		updateAllCount := len(pendingPluginIDs)
		if canUpdatePlayer {
			updateAllCount++
		}
		if updateAllCount >= 2 && !a.pluginBusy {
			summary := fmt.Sprintf("发现 %d 个插件有新版本，可一键并发更新", len(pendingPluginIDs))
			if canUpdatePlayer && len(pendingPluginIDs) > 0 {
				summary = fmt.Sprintf("发现主程序及 %d 个插件有新版本，可一键并发更新", len(pendingPluginIDs))
			}
			ui.Box(c.Key("plugin-update-all-banner")).FillWidth().Padding(12, 28, 0, 28).Children(func() {
				ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Padding(10, 14).Radius(10).
					Background(appleBlue.Alpha(.10)).Border(1, appleBlue.Alpha(.24)).Children(func() {
					ui.Text(c, summary).Grow(1).MinWidth(0).FontSize(12.5).FontWeight(500).TextColor(appleInk).Wrap()
					primaryButton(c.Key("update-all-items"), "全部更新").OnClick(a.updateAllAvailable)
				})
			})
		}

		activeCount := a.activePluginTaskCount()
		if a.pluginBusy {
			ui.Box(c.Key("plugin-status-banner")).FillWidth().Padding(12, 28, 0, 28).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(10).
					Background(appleBlue.Alpha(.08)).Border(1, appleBlue.Alpha(.2)).Children(func() {
					ui.Spinner(c)
					msg := a.pluginMessage
					if msg == "" {
						msg = "正在处理插件…"
					}
					ui.Text(c, msg).Grow(1).MinWidth(0).FontSize(12.5).TextColor(appleInk).Wrap()
					if a.pluginInstallCancel != nil {
						button(c.Key("cancel-plugin-task"), "取消安装").OnClick(a.cancelPluginInstall)
					}
				})
			})
		} else if activeCount > 0 {
			summary := fmt.Sprintf("正在并发更新 %d 个插件…", activeCount)
			if a.playerUpdate.busy {
				pct := min(100, max(0, a.playerUpdate.progress))
				summary = fmt.Sprintf("正在并发更新主程序（%d%%）与 %d 个插件…", pct, activeCount)
			} else if activeCount == 1 {
				summary = "正在更新 1 个插件…"
			}
			ui.Box(c.Key("plugin-concurrent-banner")).FillWidth().Padding(12, 28, 0, 28).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(10).
					Background(appleBlue.Alpha(.08)).Border(1, appleBlue.Alpha(.2)).Children(func() {
					ui.Spinner(c)
					ui.Text(c, summary).Grow(1).MinWidth(0).FontSize(12.5).TextColor(appleInk).Wrap()
				})
			})
		} else if a.playerUpdate.busy {
			pct := min(100, max(0, a.playerUpdate.progress))
			ui.Box(c.Key("plugin-player-update-banner")).FillWidth().Padding(12, 28, 0, 28).Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(10).
					Background(appleBlue.Alpha(.08)).Border(1, appleBlue.Alpha(.2)).Children(func() {
					ui.Spinner(c)
					ui.Text(c, fmt.Sprintf("主程序正在更新（%d%%），可同时更新插件", pct)).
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
					ui.Text(c, a.pluginMessage).Grow(1).MinWidth(0).FontSize(12.5).TextColor(appleInk).Wrap()
					if a.pluginFailedAction != nil {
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

		structuralDisabled := a.pluginBusy || activeCount > 0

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
					task, hasTask := a.pluginTaskSnapshot(m.ID)
					updatingThis := hasTask && task.running
					failedThis := hasTask && !task.running && task.errMessage != ""
					rowActionDisabled := a.pluginBusy || updatingThis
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
								} else if failedThis {
									sub += " · 更新失败"
									subColor = ui.Hex("#ff3b30")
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
										ui.Text(c, pluginTaskInlineProgressText(task)).FontSize(12).FontWeight(500).TextColor(appleBlue).SingleLine()
									})
									if task.cancel != nil {
										button(c.Key("inline-cancel-plugin-"+m.ID), "取消").OnClick(func() {
											a.cancelPluginUpdate(m.ID)
										})
									}
								} else if pending, hasUpdate := a.pluginReleases.available[m.ID]; hasUpdate {
									primaryButton(c.Key("quick-update-plugin-"+m.ID), "更新 v"+pending.Version).Disabled(a.pluginBusy).OnClick(func() {
										a.updatePlugin(m.ID, "")
									})
								}
								if enabled && !selected {
									button(c.Key("use-plugin-"+m.ID), "使用").Disabled(rowActionDisabled).OnClick(func() { a.chooseSource(m.ID) })
								}
								moreLabel := "更多"
								if a.pluginExpandedID == m.ID {
									moreLabel = "收起"
								}
								button(c.Key("more-plugin-"+m.ID), moreLabel).Disabled(a.pluginBusy).OnClick(func() {
									if a.pluginExpandedID == m.ID {
										a.pluginExpandedID = ""
										a.pluginConfirmUninstallID = ""
									} else {
										a.pluginExpandedID = m.ID
										a.pluginConfirmUninstallID = ""
									}
								})
								on := enabled
								sw := ui.Switch(c.Key("switch-plugin-"+m.ID), &on).Disabled(structuralDisabled)
								if sw.Changed() {
									a.setPluginEnabled(m.ID, on)
								}
							})
						})
						if failedThis {
							ui.Box(c.Key("plugin-error-row-"+m.ID)).FillWidth().Padding(0, 16, 12, 62).Children(func() {
								ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(8, 12).Radius(10).
									Background(ui.RGBA(255, 59, 48, .09)).Border(1, ui.RGBA(255, 59, 48, .28)).Children(func() {
									ui.Text(c, task.errMessage).Grow(1).MinWidth(0).FontSize(12).TextColor(appleInk).Wrap()
									if task.retryAction != nil {
										retry := task.retryAction
										primaryButton(c.Key("retry-plugin-row-"+m.ID), "重试").Disabled(a.pluginBusy).OnClick(retry)
									}
									button(c.Key("dismiss-plugin-row-"+m.ID), "关闭").OnClick(func() {
										a.dismissPluginTaskError(m.ID)
									})
								})
							})
						}
						if a.pluginExpandedID == m.ID {
							ui.Column(c.Key("plugin-actions-"+m.ID)).FillWidth().Padding(4, 16, 14, 62).Gap(10).Children(func() {
								ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
									button(c.Key("check-update-plugin-"+m.ID), "检查更新").Disabled(rowActionDisabled).OnClick(func() {
										a.checkSinglePluginUpdate(m.ID)
									})
									button(c.Key("zip-update-plugin-"+m.ID), "从 ZIP 更新…").Disabled(rowActionDisabled).OnClick(func() {
										a.choosePluginPackageFor(m.ID, false)
									})
									linkLabel := "从链接更新…"
									if a.pluginUpdateID == m.ID {
										linkLabel = "收起链接"
									}
									button(c.Key("link-update-plugin-"+m.ID), linkLabel).Disabled(rowActionDisabled).OnClick(func() {
										if a.pluginUpdateID == m.ID {
											a.pluginUpdateID = ""
											a.pluginUpdateLink = ""
										} else {
											a.pluginUpdateID = m.ID
											a.pluginUpdateLink = a.pluginManager.UpdateSource(m.ID)
										}
									})
									if a.pluginManager.UpdateSource(m.ID) != "" {
										verLabel := "历史版本"
										if a.pluginVersionBusy[m.ID] {
											verLabel = "加载版本中…"
										}
										button(c.Key("versions-plugin-"+m.ID), verLabel).Disabled(rowActionDisabled || a.pluginVersionBusy[m.ID]).OnClick(func() {
											a.loadPluginVersions(m.ID)
										})
									}
									if a.pluginConfirmUninstallID == m.ID {
										primaryButton(c.Key("confirm-uninstall-"+m.ID), "确认卸载").Disabled(structuralDisabled).OnClick(func() {
											a.pluginConfirmUninstallID = ""
											a.pluginExpandedID = ""
											a.uninstallPlugin(m.ID)
										})
										button(c.Key("cancel-uninstall-"+m.ID), "取消").OnClick(func() {
											a.pluginConfirmUninstallID = ""
										})
									} else {
										button(c.Key("uninstall-plugin-"+m.ID), "卸载插件").Disabled(structuralDisabled).OnClick(func() {
											a.pluginConfirmUninstallID = m.ID
										})
									}
								})
								if a.pluginUpdateID == m.ID {
									ui.Row(c.Key("link-update-row-"+m.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
										in := ui.TextInput(c.Key("plugin-update-link-"+m.ID), &a.pluginUpdateLink).Grow(1).MinWidth(0).
											Placeholder("输入 GitHub 仓库或 Release 链接").Label("更新链接")
										if liquidGlass() {
											in.Background(ui.RGBA(255, 255, 255, .12)).Radius(14)
										}
										primaryButton(c.Key("apply-link-update-"+m.ID), "开始更新").Disabled(rowActionDisabled || strings.TrimSpace(a.pluginUpdateLink) == "").OnClick(func() {
											a.updatePlugin(m.ID, strings.TrimSpace(a.pluginUpdateLink))
										})
									})
								}
								if a.pluginVersionBusy[m.ID] {
									ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
										ui.Spinner(c)
										ui.Text(c, "正在获取历史版本列表…").FontSize(12).TextColor(appleMuted)
									})
								} else if errMsg := a.pluginVersionErr[m.ID]; errMsg != "" {
									ui.Text(c, errMsg).FontSize(12).TextColor(ui.Hex("#ff3b30")).Wrap()
								} else if versions := a.pluginVersionList[m.ID]; len(versions) > 0 {
									ui.Column(c.Key("plugin-versions-box-"+m.ID)).FillWidth().Gap(6).Padding(10, 12).Radius(10).
										Background(appleCanvas).Border(1, appleHairline).Children(func() {
										ui.Text(c, "选择要切换或回退的版本（当前 v"+m.Version+"）").FontSize(12).TextColor(appleMuted)
										ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
											for _, rel := range versions {
												r := rel
												isCurrent := strings.TrimPrefix(r.Version, "v") == strings.TrimPrefix(m.Version, "v")
												label := r.Tag
												if label == "" {
													label = "v" + r.Version
												}
												if isCurrent {
													label += "（当前）"
												}
												button(c.Key("install-ver-"+m.ID+"-"+r.Tag), label).Disabled(rowActionDisabled || isCurrent).OnClick(func() {
													a.installPluginVersion(m.ID, r.Tag)
												})
											}
										})
									})
								}
							})
						}
					})
				}
			})

			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Margin(4, 2, 0, 2).Children(func() {
				addLabel := "安装插件…"
				if a.showPluginInstall {
					addLabel = "收起"
				}
				button(c.Key("toggle-install-plugin"), addLabel).Disabled(structuralDisabled).OnClick(func() {
					a.showPluginInstall = !a.showPluginInstall
				})
				proxyLabel := "代理设置…"
				if a.showProxySettings {
					proxyLabel = "收起代理"
				} else if a.manualProxy != "" {
					proxyLabel = "代理已启用"
				}
				button(c.Key("toggle-proxy-settings"), proxyLabel).Disabled(a.pluginBusy).OnClick(func() {
					a.showProxySettings = !a.showProxySettings
				})
				ui.Spacer(c)
				checkLabel := "检查更新"
				if a.checkingAllUpdates {
					checkLabel = "检查中…"
				}
				button(c.Key("check-all-updates"), checkLabel).Disabled(a.pluginBusy || a.checkingAllUpdates).OnClick(a.checkAllUpdatesManual)
				button(c.Key("reload-plugins"), "刷新").Disabled(structuralDisabled).OnClick(a.reloadPlugins)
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
						primaryButton(c.Key("install-plugin"), "安装").Disabled(structuralDisabled || strings.TrimSpace(a.pluginPath) == "").OnClick(func() {
							a.installPlugin(strings.TrimSpace(a.pluginPath))
						})
					})
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						button(c.Key("pick-plugin-zip"), "选择 ZIP…").Disabled(structuralDisabled).OnClick(func() { a.choosePluginPackage(false) })
						button(c.Key("pick-plugin-folder"), "选择文件夹…").Disabled(structuralDisabled).OnClick(func() { a.choosePluginPackage(true) })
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
						primaryButton(c.Key("save-manual-proxy"), "保存").Disabled(a.pluginBusy).OnClick(a.applyManualProxyInput)
						if a.manualProxy != "" || strings.TrimSpace(a.proxyInput) != "" {
							button(c.Key("clear-manual-proxy"), "清除").Disabled(a.pluginBusy).OnClick(func() {
								a.proxyInput = ""
								a.applyManualProxyInput()
							})
						}
					})
				})
			}

			// 外观主题设置卡片
			themeBox := ui.Row(c.Key("appearance-settings-card")).FillWidth().Padding(14, 16).Gap(12).AlignItems(ui.Center).
				Radius(14).Background(appleSurface).Border(1, appleHairline)
			glassCard(themeBox)
			themeBox.Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, "外观主题").FontSize(14).FontWeight(500).TextColor(appleInk)
					ui.Text(c, "支持跟随系统或手动切换浅色 / 深色模式").FontSize(12).TextColor(appleMuted)
				})
				themeIdx := 0
				switch a.getThemeMode() {
				case themeModeLight:
					themeIdx = 1
				case themeModeDark:
					themeIdx = 2
				}
				if ui.Segmented(c.Key("theme-mode-segmented"), &themeIdx, "跟随系统", "浅色", "深色").Label("外观主题").Changed() {
					mode := themeModeSystem
					toastText := "外观已设为跟随系统"
					switch themeIdx {
					case 1:
						mode = themeModeLight
						toastText = "已切换至浅色模式"
					case 2:
						mode = themeModeDark
						toastText = "已切换至深色模式"
					}
					a.setThemeMode(mode)
					a.syncTheme()
					a.savePrefs()
					a.showToast(toastText)
				}
			})

			// 数据、日志与临时缓存工具卡片
			toolsBox := ui.Column(c.Key("data-tools-card")).FillWidth().Padding(14, 16).Gap(10).
				Radius(14).Background(appleSurface).Border(1, appleHairline)
			glassCard(toolsBox)
			toolsBox.Children(func() {
				ui.Text(c, "数据与工具").FontSize(14).FontWeight(500).TextColor(appleInk)
				cacheCount, cacheBytes := tempCacheSummary(a.dataDir)
				cacheDesc := "当前无临时缓存文件"
				if cacheCount > 0 {
					cacheDesc = fmt.Sprintf("临时缓存：%d 个文件（约 %s）", cacheCount, formatDataSize(cacheBytes))
				}
				ui.Text(c, cacheDesc).FontSize(12).TextColor(appleMuted)
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
					button(c.Key("open-data-dir"), "打开数据目录").Disabled(a.dataDir == "").OnClick(func() {
						if err := openDirectoryInShell(a.dataDir); err != nil {
							a.showErrorToast("无法打开数据目录：" + err.Error())
						}
					})
					button(c.Key("open-log-dir"), "打开日志目录").OnClick(func() {
						if err := openDirectoryInShell(debugLogDirFor(a.dataDir)); err != nil {
							a.showErrorToast("无法打开日志目录：" + err.Error())
						}
					})
					button(c.Key("clear-temp-cache"), "清理临时缓存").Disabled(structuralDisabled).OnClick(func() {
						removed, freed, err := clearTempCache(a.dataDir)
						if err != nil {
							a.showErrorToast("清理缓存失败：" + err.Error())
							return
						}
						if removed == 0 {
							a.showToast("没有需要清理的临时缓存")
							return
						}
						a.showToast(fmt.Sprintf("已清理 %d 个临时文件（释放 %s）", removed, formatDataSize(freed)))
					})
				})
			})
		})
	})
}
