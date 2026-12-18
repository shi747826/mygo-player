package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"mygo-player/internal/plugins"
)

func (a *app) setPluginEnabled(id string, enabled bool) {
	a.changePlugins(func() error { return a.pluginManager.SetEnabled(id, enabled) }, "")
}

func (a *app) choosePluginPackage(directory bool) {
	a.choosePluginPackageFor("", directory)
}

func (a *app) choosePluginPackageFor(id string, directory bool) {
	if a.win == nil || a.closed || a.pluginBusy {
		return
	}
	if a.playerUpdate.busy {
		a.pluginMessage = "主程序正在更新，请等待完成后再操作插件"
		return
	}
	opts := mygo.OpenDialogOptions{Parent: a.win, Title: "选择插件 ZIP", ButtonLabel: "安装"}
	if id != "" {
		opts.ButtonLabel = "更新"
	}
	if directory {
		opts.Title = "选择插件文件夹"
		opts.Directory = true
	} else {
		opts.Filters = []mygo.FileFilter{{Name: "插件 ZIP", Extensions: []string{"zip"}}}
	}
	paths, err := mygo.Dialog.Open(opts)
	if a.closed {
		return
	}
	if err != nil {
		a.pluginMessage = "无法打开文件选择器：" + err.Error()
		return
	}
	if len(paths) > 0 {
		if id == "" {
			a.installPlugin(paths[0])
		} else {
			a.updatePlugin(id, paths[0])
		}
	}
}

func (a *app) installPlugin(path string) {
	if path == "" {
		return
	}
	a.installOrUpdatePlugin("", path, "")
}

func (a *app) updatePlugin(id, input string) {
	a.installOrUpdatePlugin(id, input, "")
}

func (a *app) installPluginVersion(id, tag string) {
	a.installOrUpdatePlugin(id, "", tag)
}

func (a *app) installOrUpdatePlugin(id, input, tag string) {
	if a.pluginManager == nil || a.closed || a.pluginBusy {
		return
	}
	if a.playerUpdate.busy {
		a.pluginMessage = "主程序正在更新，请等待完成后再更新插件"
		return
	}
	updating := id != ""
	ctx, cancel := context.WithCancel(a.ctx)
	a.pluginInstallCancel = cancel
	a.pluginUpdating = updating
	a.pluginUpdatingID = id
	a.pluginProgressStage = "prepare"
	a.pluginDownloadedBytes = 0
	a.pluginTotalBytes = 0
	a.pluginSpeedBytes = 0
	a.pluginErrStage = ""
	a.pluginFailedAction = nil

	var stageMu sync.Mutex
	lastStage := "prepare"
	setStage := func(s string) {
		if s == "" {
			return
		}
		stageMu.Lock()
		lastStage = s
		stageMu.Unlock()
	}
	getStage := func() string {
		stageMu.Lock()
		defer stageMu.Unlock()
		return lastStage
	}

	message := "插件已安装，开启后即可使用"
	if updating {
		if tag != "" {
			message = "插件已切换至 " + tag
		} else {
			message = "插件已更新"
		}
	}
	retryAction := func() {
		a.installOrUpdatePlugin(id, input, tag)
	}
	a.changePluginsWithMeta(func() error {
		defer cancel()
		progress := func(p plugins.DownloadProgress) {
			setStage(p.Stage)
			msg := formatPluginProgressMessage(p, updating)
			apply := func() {
				if !a.closed && a.pluginBusy && ctx.Err() == nil {
					a.pluginProgressStage = p.Stage
					if p.Stage == "github:download" {
						a.pluginDownloadedBytes = p.DownloadedBytes
						a.pluginTotalBytes = p.TotalBytes
						a.pluginSpeedBytes = p.SpeedBytesPerSec
					}
					a.pluginMessage = msg
				}
			}
			if a.win != nil {
				a.win.Update(apply)
			} else {
				apply()
			}
		}
		if updating {
			var err error
			if tag != "" {
				_, err = a.pluginManager.InstallVersionWithDetailProgress(ctx, id, tag, progress)
			} else {
				_, err = a.pluginManager.UpdateFromWithDetailProgress(ctx, id, input, progress)
			}
			if err == nil && a.win != nil {
				a.win.Update(func() {
					delete(a.pluginReleases.available, id)
				})
			}
			return err
		}
		_, err := a.pluginManager.InstallFromWithDetailProgress(ctx, input, progress)
		return err
	}, message, getStage, retryAction)
}

func formatPluginProgressMessage(p plugins.DownloadProgress, updating bool) string {
	switch p.Stage {
	case "github:download":
		if p.TotalBytes > 0 {
			pct := min(100, int(100*p.DownloadedBytes/p.TotalBytes))
			if p.SpeedBytesPerSec >= 1024 {
				return fmt.Sprintf("正在下载插件安装包 %d%% (%s/%s · %s)", pct, formatDataSize(p.DownloadedBytes), formatDataSize(p.TotalBytes), formatDataSpeed(p.SpeedBytesPerSec))
			}
			return fmt.Sprintf("正在下载插件安装包 %d%% (%s/%s)", pct, formatDataSize(p.DownloadedBytes), formatDataSize(p.TotalBytes))
		}
		if p.DownloadedBytes > 0 {
			if p.SpeedBytesPerSec >= 1024 {
				return fmt.Sprintf("正在下载插件安装包 (%s · %s)", formatDataSize(p.DownloadedBytes), formatDataSpeed(p.SpeedBytesPerSec))
			}
			return fmt.Sprintf("正在下载插件安装包 (%s)", formatDataSize(p.DownloadedBytes))
		}
		return pluginInstallStage(p.Stage)
	case "github:install":
		if updating {
			return "下载完成，正在校验并更新插件…"
		}
		return pluginInstallStage(p.Stage)
	case "github:complete":
		if updating {
			return "插件更新完成，正在刷新列表…"
		}
		return pluginInstallStage(p.Stage)
	default:
		return pluginInstallStage(p.Stage)
	}
}

func (a *app) pluginInlineProgressText() string {
	switch a.pluginProgressStage {
	case "", "prepare", "github:credentials":
		return "准备中…"
	case "github:release":
		return "连接中…"
	case "github:download":
		if a.pluginTotalBytes > 0 {
			pct := min(100, int(100*a.pluginDownloadedBytes/a.pluginTotalBytes))
			if a.pluginSpeedBytes >= 1024 {
				return fmt.Sprintf("下载 %d%% (%s/%s · %s)", pct, formatDataSize(a.pluginDownloadedBytes), formatDataSize(a.pluginTotalBytes), formatDataSpeed(a.pluginSpeedBytes))
			}
			return fmt.Sprintf("下载 %d%% (%s/%s)", pct, formatDataSize(a.pluginDownloadedBytes), formatDataSize(a.pluginTotalBytes))
		}
		if a.pluginDownloadedBytes > 0 {
			if a.pluginSpeedBytes >= 1024 {
				return fmt.Sprintf("下载 %s · %s", formatDataSize(a.pluginDownloadedBytes), formatDataSpeed(a.pluginSpeedBytes))
			}
			return fmt.Sprintf("下载 %s", formatDataSize(a.pluginDownloadedBytes))
		}
		return "下载中…"
	case "github:install":
		return "安装中…"
	case "github:complete":
		return "完成中…"
	default:
		return "更新中…"
	}
}

func pluginStageLabel(stage string) string {
	switch stage {
	case "github:credentials":
		return "读取登录凭据"
	case "github:release":
		return "连接 GitHub"
	case "github:download":
		return "下载插件安装包"
	case "github:install":
		return "校验并安装插件"
	default:
		return "插件操作"
	}
}

func formatDataSize(b int64) string {
	if b < 0 {
		b = 0
	}
	const (
		kb = 1024
		mb = 1024 * kb
	)
	switch {
	case b >= mb:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(mb))
	case b >= kb:
		return fmt.Sprintf("%.0f KB", float64(b)/float64(kb))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatDataSpeed(bps float64) string {
	const (
		kb = 1024.0
		mb = 1024.0 * kb
	)
	if bps >= mb {
		return fmt.Sprintf("%.1f MB/s", bps/mb)
	}
	return fmt.Sprintf("%.0f KB/s", bps/kb)
}

func pluginInstallStage(stage string) string {
	switch stage {
	case "github:credentials":
		return "正在读取 GitHub 登录凭据…"
	case "github:release":
		return "正在连接 GitHub，获取插件版本…"
	case "github:download":
		return "正在下载插件安装包…"
	case "github:install":
		return "下载完成，正在校验并安装…"
	case "github:complete":
		return "插件安装完成，正在刷新列表…"
	default:
		return "正在安装插件…"
	}
}

func (a *app) cancelPluginInstall() {
	if a.pluginInstallCancel != nil {
		a.pluginInstallCancel()
		a.pluginMessage = "正在取消安装…"
		if a.pluginUpdating {
			a.pluginMessage = "正在取消更新…"
		}
	}
}

func (a *app) applyManualProxyInput() {
	raw := strings.TrimSpace(a.proxyInput)
	var msg string
	if raw == "" {
		a.manualProxy = ""
		a.proxyInput = ""
		plugins.SetManualProxy("")
		a.pluginErrStage = ""
		a.pluginFailedAction = nil
		msg = "已清除手动代理，将自动跟随系统代理"
		a.pluginMessage = msg
		a.savePrefs()
		a.showToast("已清除手动代理")
	} else {
		normalized := plugins.SetManualProxy(raw)
		if normalized == "" {
			a.pluginErrStage = "代理配置"
			a.pluginFailedAction = nil
			a.pluginMessage = "代理地址格式无效，请输入如 http://127.0.0.1:7897 或 socks5://127.0.0.1:1080"
			a.showErrorToast("代理地址格式无效")
			return
		}
		a.manualProxy = normalized
		a.proxyInput = normalized
		a.pluginErrStage = ""
		a.pluginFailedAction = nil
		msg = "已启用手动代理：" + normalized
		a.pluginMessage = msg
		a.savePrefs()
		a.showToast("已保存代理设置")
	}
	// 自动静默重启已运行的插件子进程，确保代理变更立即生效。
	if a.pluginManager != nil && !a.pluginBusy && !a.playerUpdate.busy {
		a.restartPluginsSilently(msg)
	}
}

// restartPluginsSilently closes and re-opens enabled plugin subprocesses so
// updated proxy settings take effect immediately without showing install errors.
func (a *app) restartPluginsSilently(doneMessage string) {
	if a.pluginManager == nil || a.pluginBusy || a.playerUpdate.busy {
		return
	}
	a.changePlugins(func() error { return nil }, doneMessage)
}

func (a *app) checkSinglePluginUpdate(id string) {
	if a.pluginManager == nil || a.closed || a.win == nil || id == "" {
		return
	}
	if a.pluginManager.UpdateSource(id) == "" {
		a.pluginErrStage = ""
		a.pluginFailedAction = nil
		a.pluginMessage = "该插件未配置 GitHub 更新地址，请通过 ZIP 或链接更新"
		return
	}
	a.pluginErrStage = ""
	a.pluginFailedAction = nil
	a.pluginMessage = "正在检查插件更新…"
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		rel, err := a.pluginManager.CheckPluginUpdate(ctx, id)
		a.win.Update(func() {
			if a.closed {
				return
			}
			if err != nil {
				a.pluginErrStage = "检查更新"
				a.pluginMessage = "检查插件更新失败：" + err.Error()
				return
			}
			if rel == nil {
				delete(a.pluginReleases.available, id)
				a.pluginErrStage = ""
				a.pluginMessage = "该插件已是最新版本"
				return
			}
			if a.pluginReleases.available == nil {
				a.pluginReleases.available = map[string]plugins.ReleaseInfo{}
			}
			a.pluginReleases.available[id] = *rel
			a.pluginErrStage = ""
			a.pluginMessage = "发现插件新版本 v" + rel.Version
		})
	}()
}

func (a *app) loadPluginVersions(id string) {
	if a.pluginManager == nil || a.closed || a.win == nil || id == "" {
		return
	}
	if a.pluginVersionBusy == nil {
		a.pluginVersionBusy = map[string]bool{}
	}
	if a.pluginVersionBusy[id] {
		return
	}
	if a.pluginVersionErr == nil {
		a.pluginVersionErr = map[string]string{}
	}
	a.pluginVersionBusy[id] = true
	a.pluginVersionErr[id] = ""
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		list, err := a.pluginManager.ListPluginReleases(ctx, id, 10)
		a.win.Update(func() {
			if a.closed {
				return
			}
			a.pluginVersionBusy[id] = false
			if err != nil {
				a.pluginVersionErr[id] = "获取历史版本失败：" + err.Error()
				return
			}
			if a.pluginVersionList == nil {
				a.pluginVersionList = map[string][]plugins.ReleaseInfo{}
			}
			a.pluginVersionList[id] = list
			if len(list) == 0 {
				a.pluginVersionErr[id] = "未找到可切换的历史版本"
			}
		})
	}()
}

func (a *app) uninstallPlugin(id string) {
	a.changePlugins(func() error { return a.pluginManager.Uninstall(id) }, "插件已卸载，本地观看记录已保留")
}
func (a *app) reloadPlugins() {
	a.changePlugins(func() error { return a.pluginManager.Reload() }, "")
}

// Stop users of a process before replacing packages. Package IO and handshakes
// happen away from the UI thread; the complete new registry is applied together.
func (a *app) changePlugins(work func() error, message string) {
	a.changePluginsWithMeta(work, message, nil, nil)
}

func (a *app) changePluginsWithMeta(work func() error, message string, getStage func() string, retryAction func()) {
	if a.pluginManager == nil || a.pluginBusy {
		return
	}
	if a.playerUpdate.busy {
		a.pluginMessage = "主程序正在更新，请等待完成后再操作插件"
		return
	}
	a.pluginBusy = true
	a.pluginErrStage = ""
	a.pluginFailedAction = nil
	if message != "" {
		a.pluginMessage = "正在准备更新插件…"
		if !a.pluginUpdating {
			a.pluginMessage = "正在准备安装插件…"
		}
	} else {
		a.pluginMessage = ""
	}
	previous := a.source
	if a.sourceSearch == nil {
		a.sourceSearch = map[string]string{}
	}
	a.sourceSearch[previous] = a.searchedQuery
	a.resetSourceAccount()
	a.playID++
	a.stopPlayer()
	a.clearPreloads()
	if a.listCancel != nil {
		a.listCancel()
	}
	if a.detailCancel != nil {
		a.detailCancel()
	}
	if a.prefetchCancel != nil {
		a.prefetchCancel()
	}
	a.listID++
	a.detailID++
	a.prefetchGen++
	a.busy = false
	a.detailBusy = false
	a.prefetching = false
	a.calendar = nil
	a.calendarBusy = false
	a.selected.ID = ""
	a.items = nil
	a.episodes = nil
	a.seasons = nil
	run := func() {
		_ = a.pluginManager.Close()
		err := work()
		clients := map[string]*plugins.Client{}
		for _, m := range a.pluginManager.Manifests() {
			if !a.pluginManager.Enabled(m.ID) {
				continue
			}
			c, e := a.pluginManager.Open(a.ctx, m.ID)
			if e != nil {
				if err == nil {
					err = fmt.Errorf("%s: %w", m.Name, e)
				}
				continue
			}
			clients[m.ID] = c
		}
		failedStage := ""
		if err != nil && getStage != nil {
			failedStage = getStage()
		}
		apply := func() {
			if a.closed {
				return
			}
			a.pluginHostMu.Lock()
			a.pluginClients = clients
			a.source = ""
			if clients[previous] != nil {
				a.source = previous
			} else {
				for _, m := range a.pluginManager.Manifests() {
					if clients[m.ID] != nil {
						a.source = m.ID
						break
					}
				}
			}
			a.pluginHostMu.Unlock()
			if a.source != previous {
				a.query = ""
				a.searchedQuery = a.sourceSearch[a.source]
				a.channel, a.hgSort = "", ""
				a.channelSel, a.hgSortSel = 0, 0
			}
			if e := a.ensureSourceStore(a.source); e != nil && err == nil {
				err = e
			}
			a.refreshStore()
			a.pluginBusy = false
			a.pluginInstallCancel = nil
			updating := a.pluginUpdating
			a.pluginUpdating = false
			a.pluginUpdatingID = ""
			a.pluginProgressStage = ""
			a.pluginDownloadedBytes = 0
			a.pluginTotalBytes = 0
			a.pluginSpeedBytes = 0
			a.pluginMessage = message
			a.pluginErrStage = ""
			a.pluginFailedAction = nil
			switch {
			case errors.Is(err, plugins.ErrNoPluginUpdate):
				a.pluginMessage = "未找到比当前版本更新的插件"
			case updating && errors.Is(err, context.Canceled):
				a.pluginMessage = "已取消更新"
			case errors.Is(err, context.Canceled):
				a.pluginMessage = "已取消安装，可重试或安装本地 ZIP"
			case errors.Is(err, plugins.ErrDownloadStalled):
				a.pluginErrStage = pluginStageLabel(failedStage)
				a.pluginFailedAction = retryAction
				a.pluginMessage = fmt.Sprintf("%s失败：下载停滞超时（30 秒无新数据），已保留断点进度，请检查网络或代理后重试", a.pluginErrStage)
			case updating && errors.Is(err, context.DeadlineExceeded):
				a.pluginErrStage = pluginStageLabel(failedStage)
				a.pluginFailedAction = retryAction
				a.pluginMessage = fmt.Sprintf("%s超时。若网络需要代理，请开启系统代理或配置手动代理后重试，也可选择新版 ZIP", a.pluginErrStage)
			case errors.Is(err, context.DeadlineExceeded):
				a.pluginErrStage = pluginStageLabel(failedStage)
				a.pluginFailedAction = retryAction
				a.pluginMessage = fmt.Sprintf("%s超时，请检查系统代理或配置手动代理后重试，或下载插件 ZIP 后本地安装", a.pluginErrStage)
			case err != nil:
				a.pluginErrStage = pluginStageLabel(failedStage)
				a.pluginFailedAction = retryAction
				a.pluginMessage = fmt.Sprintf("%s失败：%s", a.pluginErrStage, err.Error())
			case updating:
				a.pluginUpdateID, a.pluginUpdateLink = "", ""
			}
			a.restoreAccount()
		}
		if a.win != nil {
			a.win.Update(apply)
		} else {
			apply()
		}
	}
	if a.win != nil {
		go run()
	} else {
		run()
	}
}

func (a *app) switchPlugin(id string) {
	a.switchPluginToPage(id, "推荐", "")
}

func (a *app) switchPluginToPage(id, targetPage, targetQuery string) {
	if a.pluginBusy || a.pluginManager == nil || !a.pluginManager.Enabled(id) || !a.hasPluginClient(id) {
		return
	}
	if err := a.ensureSourceStore(id); err != nil {
		a.pluginMessage = err.Error()
		return
	}
	a.stopPlayer()
	a.clearPreloads()
	a.resetSourceAccount()
	a.playID++
	if a.prefetchCancel != nil {
		a.prefetchCancel()
	}
	a.prefetchGen++
	a.prefetching = false
	if a.detailCancel != nil {
		a.detailCancel()
	}
	a.detailID++
	a.calendar = nil
	a.calendarBusy = false
	if a.sourceSearch == nil {
		a.sourceSearch = map[string]string{}
	}
	a.sourceSearch[a.source] = a.searchedQuery
	a.searchedQuery = a.sourceSearch[id]
	a.pluginHostMu.Lock()
	a.source = id
	a.pluginHostMu.Unlock()
	a.query = targetQuery
	if targetPage == "搜索" && targetQuery != "" {
		a.searchedQuery = targetQuery
	}
	a.channel = ""
	a.channelSel = 0
	a.hgSort = ""
	a.hgSortSel = 0
	a.calendar = nil
	a.calendarBusy = false
	a.selected.ID = ""
	a.episodes = nil
	a.seasons = nil
	a.showPlayer = false
	a.refreshStore()
	a.restoreAccount()
	if targetPage == "" {
		targetPage = "推荐"
	}
	a.loadPage(targetPage, false)
}
