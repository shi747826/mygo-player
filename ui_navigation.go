// SPDX-License-Identifier: AGPL-3.0-only
// Navigation adapted from egoist/mygo-music, internal/app/ui_main.go.
// Copyright mygo-music contributors. Modified for MyGo Player (2026).
package main

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"mygo-player/internal/catalog"
)

func (a *app) navigate(page, query string) {
	a.query = query
	a.selected = catalog.Series{}
	a.episodes = nil
	a.seasons = nil
	a.loadPage(page, false)
}
func (a *app) dismissActiveLayer() {
	if a.fullscreenVideo {
		a.exitFullscreen()
		return
	}
	if a.windowFullscreen {
		a.windowFullscreen = false
		return
	}
	if a.showPlayer {
		a.leavePlayer()
		return
	}
	if a.selected.ID != "" {
		if a.detailCancel != nil {
			a.detailCancel()
		}
		a.detailID++
		a.detailBusy = false
		a.selected = catalog.Series{}
	}
}
func (a *app) submitSearch() {
	q := strings.TrimSpace(a.query)
	if q == "" {
		return
	}
	a.recordSearchHistory(q)
	a.navigate("搜索", q)
}
func (a *app) clearSearch() {
	a.query = ""
	if a.page == "搜索" {
		a.navigate("推荐", "")
	}
	a.searchedQuery = ""
}
func (a *app) shellShortcuts(c *ui.Context) {
	c.OnShortcut(ui.Cmd, ui.KeyR, func() {
		if a.busy {
			return
		}
		if a.page == "搜索" {
			a.query = a.searchedQuery
		}
		a.loadPage(a.page, false)
	})
	c.OnShortcut(ui.Cmd, ui.KeyF, func() { a.sidebarCollapsed = false; a.searchBox.Focus(c) })
	if a.showPlayer && !c.Focused(a.searchBox) && a.page != "插件" {
		c.OnShortcut(0, ui.KeySpace, func() {
			if a.player != nil {
				if a.player.Playing() {
					a.player.Pause()
				} else {
					a.player.Play()
				}
			}
		})
	}
	c.OnShortcut(0, ui.KeyEscape, func() {
		if a.playerUpdate.showRestartDialog {
			a.playerUpdate.showRestartDialog = false
			return
		}
		if a.playerUpdate.errMessage != "" {
			a.playerUpdate.errMessage = ""
			return
		}
		a.dismissActiveLayer()
	})
}

func (a *app) chooseSource(id string) {
	if a.pluginManager == nil || id == a.source || !a.pluginManager.Enabled(id) || !a.hasPluginClient(id) {
		return
	}
	if a.page == "搜索" && strings.TrimSpace(a.searchedQuery) != "" {
		q := strings.TrimSpace(a.searchedQuery)
		a.switchPluginToPage(id, "搜索", q)
		return
	}
	a.switchPlugin(id)
}

func (a *app) leavePlayer() {
	a.showPlayer = false
	a.stopPlayer()
	a.playMessage = ""
	a.setPortrait(false)
}
