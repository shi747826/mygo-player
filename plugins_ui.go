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

type pluginUpdateTask struct {
	id              string
	running         bool
	cancel          context.CancelFunc
	stage           string
	downloadedBytes int64
	totalBytes      int64
	speedBytes      float64
	errStage        string
	errMessage      string
	retryAction     func()
}

func (a *app) runOnUI(fn func()) {
	if a.win != nil {
		a.win.Update(fn)
		return
	}
	a.uiUpdateMu.Lock()
	defer a.uiUpdateMu.Unlock()
	fn()
}

func (a *app) pluginTaskSnapshot(id string) (pluginUpdateTask, bool) {
	a.pluginTasksMu.RLock()
	defer a.pluginTasksMu.RUnlock()
	t := a.pluginTasks[id]
	if t == nil {
		return pluginUpdateTask{}, false
	}
	return *t, true
}

func (a *app) isPluginTaskRunning(id string) bool {
	a.pluginTasksMu.RLock()
	defer a.pluginTasksMu.RUnlock()
	t := a.pluginTasks[id]
	return t != nil && t.running
}

func (a *app) activePluginTaskCount() int {
	a.pluginTasksMu.RLock()
	defer a.pluginTasksMu.RUnlock()
	n := 0
	for _, t := range a.pluginTasks {
		if t != nil && t.running {
			n++
		}
	}
	return n
}

func (a *app) hasActivePluginTasks() bool {
	return a.activePluginTaskCount() > 0
}

func (a *app) hasPendingPluginWork() bool {
	return a.pluginBusy || a.hasActivePluginTasks()
}

func (a *app) pendingPluginUpdateIDs() []string {
	if a.pluginManager == nil || len(a.pluginReleases.available) == 0 {
		return nil
	}
	manifests := a.pluginManager.Manifests()
	ids := make([]string, 0, len(a.pluginReleases.available))
	for _, m := range manifests {
		if _, ok := a.pluginReleases.available[m.ID]; !ok {
			continue
		}
		if a.isPluginTaskRunning(m.ID) {
			continue
		}
		ids = append(ids, m.ID)
	}
	return ids
}

func (a *app) updateAllAvailable() {
	if a.closed || a.pluginBusy {
		return
	}
	ids := a.pendingPluginUpdateIDs()
	for _, id := range ids {
		a.updatePlugin(id, "")
	}
	if a.canStartPlayerUpdate() {
		a.startPlayerUpdate()
	}
}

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
	if id == "" && a.hasActivePluginTasks() {
		return
	}
	if id != "" && a.isPluginTaskRunning(id) {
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
	if id == "" {
		return
	}
	a.startPluginUpdateTask(id, input, "")
}

func (a *app) installPluginVersion(id, tag string) {
	if id == "" {
		return
	}
	a.startPluginUpdateTask(id, "", tag)
}

func (a *app) startPluginUpdateTask(id, input, tag string) {
	if a.pluginManager == nil || a.closed || a.pluginBusy || id == "" {
		return
	}
	a.pluginTasksMu.Lock()
	if a.pluginTasks == nil {
		a.pluginTasks = map[string]*pluginUpdateTask{}
	}
	if existing := a.pluginTasks[id]; existing != nil && existing.running {
		a.pluginTasksMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	task := &pluginUpdateTask{
		id:      id,
		running: true,
		cancel:  cancel,
		stage:   "prepare",
	}
	a.pluginTasks[id] = task
	a.pluginTasksMu.Unlock()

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

	successMsg := "插件已更新"
	if tag != "" {
		successMsg = "插件已切换至 " + tag
	}
	for _, m := range a.pluginManager.Manifests() {
		if m.ID == id && strings.TrimSpace(m.Name) != "" {
			if tag != "" {
				successMsg = m.Name + " 已切换至 " + tag
			} else {
				successMsg = m.Name + " 已更新"
			}
			break
		}
	}

	retryAction := func() {
		a.startPluginUpdateTask(id, input, tag)
	}
	runner := a.pluginUpdateRunner

	go func() {
		defer cancel()
		progress := func(p plugins.DownloadProgress) {
			setStage(p.Stage)
			if ctx.Err() != nil {
				return
			}
			a.pluginTasksMu.Lock()
			if cur := a.pluginTasks[id]; cur == task && cur.running {
				cur.stage = p.Stage
				if p.Stage == "github:download" {
					cur.downloadedBytes = p.DownloadedBytes
					cur.totalBytes = p.TotalBytes
					cur.speedBytes = p.SpeedBytesPerSec
				}
			}
			a.pluginTasksMu.Unlock()
			if a.win != nil {
				a.win.Update(func() {})
			}
		}

		var err error
		if runner != nil {
			err = runner(ctx, id, input, tag, progress)
		} else if tag != "" {
			_, err = a.pluginManager.InstallVersionWithDetailProgress(ctx, id, tag, progress)
		} else {
			_, err = a.pluginManager.UpdateFromWithDetailProgress(ctx, id, input, progress)
		}

		var newClient *plugins.Client
		if err == nil && runner == nil && a.pluginManager.Enabled(id) {
			c, openErr := a.pluginManager.Open(a.ctx, id)
			if openErr != nil {
				err = openErr
			} else {
				newClient = c
			}
		}

		failedStage := ""
		if err != nil {
			failedStage = getStage()
		}

		a.runOnUI(func() {
			if a.closed {
				return
			}
			if err == nil {
				if newClient != nil {
					a.pluginHostMu.Lock()
					if a.pluginClients == nil {
						a.pluginClients = map[string]*plugins.Client{}
					}
					a.pluginClients[id] = newClient
					a.pluginHostMu.Unlock()
				}
				delete(a.pluginReleases.available, id)
				a.pluginTasksMu.Lock()
				if a.pluginTasks[id] == task {
					delete(a.pluginTasks, id)
				}
				a.pluginTasksMu.Unlock()
				if a.pluginUpdateID == id {
					a.pluginUpdateID, a.pluginUpdateLink = "", ""
				}
				if a.source == id {
					a.reconnectActivePluginSource(id)
				} else if a.source == "" && a.pluginManager.Enabled(id) && a.hasPluginClient(id) {
					a.pluginHostMu.Lock()
					a.source = id
					a.pluginHostMu.Unlock()
					_ = a.ensureSourceStore(id)
					a.refreshStore()
					a.restoreAccount()
				}
				a.pluginErrStage = ""
				a.pluginFailedAction = nil
				a.pluginMessage = successMsg
				return
			}

			if errors.Is(err, plugins.ErrNoPluginUpdate) {
				a.pluginTasksMu.Lock()
				if a.pluginTasks[id] == task {
					delete(a.pluginTasks, id)
				}
				a.pluginTasksMu.Unlock()
				a.pluginErrStage = ""
				a.pluginFailedAction = nil
				a.pluginMessage = "未找到比当前版本更新的插件"
				return
			}
			if errors.Is(err, context.Canceled) {
				a.pluginTasksMu.Lock()
				if a.pluginTasks[id] == task {
					delete(a.pluginTasks, id)
				}
				a.pluginTasksMu.Unlock()
				a.pluginErrStage = ""
				a.pluginFailedAction = nil
				a.pluginMessage = "已取消更新"
				return
			}

			stageLabel := pluginStageLabel(failedStage)
			var errMsg string
			switch {
			case errors.Is(err, plugins.ErrDownloadStalled):
				errMsg = fmt.Sprintf("%s失败：下载停滞超时（30 秒无新数据），已保留断点进度，请检查网络或代理后重试", stageLabel)
			case errors.Is(err, context.DeadlineExceeded):
				errMsg = fmt.Sprintf("%s超时。若网络需要代理，请开启系统代理或配置手动代理后重试，也可选择新版 ZIP", stageLabel)
			default:
				errMsg = fmt.Sprintf("%s失败：%s", stageLabel, err.Error())
			}
			a.pluginTasksMu.Lock()
			if a.pluginTasks[id] == task {
				task.running = false
				task.cancel = nil
				task.errStage = stageLabel
				task.errMessage = errMsg
				task.retryAction = retryAction
			}
			a.pluginTasksMu.Unlock()
		})
	}()
}

func (a *app) reconnectActivePluginSource(id string) {
	if a.source != id {
		return
	}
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
	_ = a.ensureSourceStore(id)
	a.refreshStore()
	a.restoreAccount()
}

func (a *app) cancelPluginUpdate(id string) {
	a.pluginTasksMu.Lock()
	task := a.pluginTasks[id]
	var cancel context.CancelFunc
	if task != nil && task.running && task.cancel != nil {
		cancel = task.cancel
		task.stage = "canceling"
	}
	a.pluginTasksMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *app) dismissPluginTaskError(id string) {
	a.pluginTasksMu.Lock()
	if task := a.pluginTasks[id]; task != nil && !task.running {
		delete(a.pluginTasks, id)
	}
	a.pluginTasksMu.Unlock()
}

func (a *app) installOrUpdatePlugin(id, input, tag string) {
	if id != "" {
		a.startPluginUpdateTask(id, input, tag)
		return
	}
	if a.pluginManager == nil || a.closed || a.pluginBusy || a.hasActivePluginTasks() {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.pluginInstallCancel = cancel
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
	retryAction := func() {
		a.installOrUpdatePlugin("", input, "")
	}
	a.changePluginsWithMeta(func() error {
		defer cancel()
		progress := func(p plugins.DownloadProgress) {
			setStage(p.Stage)
			msg := formatPluginProgressMessage(p, false)
			apply := func() {
				if !a.closed && a.pluginBusy && ctx.Err() == nil {
					a.pluginMessage = msg
				}
			}
			a.runOnUI(apply)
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

func pluginTaskInlineProgressText(task pluginUpdateTask) string {
	switch task.stage {
	case "", "prepare", "github:credentials":
		return "准备中…"
	case "canceling":
		return "取消中…"
	case "github:release":
		return "连接中…"
	case "github:download":
		if task.totalBytes > 0 {
			pct := min(100, int(100*task.downloadedBytes/task.totalBytes))
			if task.speedBytes >= 1024 {
				return fmt.Sprintf("下载 %d%% (%s/%s · %s)", pct, formatDataSize(task.downloadedBytes), formatDataSize(task.totalBytes), formatDataSpeed(task.speedBytes))
			}
			return fmt.Sprintf("下载 %d%% (%s/%s)", pct, formatDataSize(task.downloadedBytes), formatDataSize(task.totalBytes))
		}
		if task.downloadedBytes > 0 {
			if task.speedBytes >= 1024 {
				return fmt.Sprintf("下载 %s · %s", formatDataSize(task.downloadedBytes), formatDataSpeed(task.speedBytes))
			}
			return fmt.Sprintf("下载 %s", formatDataSize(task.downloadedBytes))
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
	if a.pluginManager != nil && !a.hasPendingPluginWork() {
		a.restartPluginsSilently(msg)
	}
}

// restartPluginsSilently closes and re-opens enabled plugin subprocesses so
// updated proxy settings take effect immediately without showing install errors.
func (a *app) restartPluginsSilently(doneMessage string) {
	if a.pluginManager == nil || a.hasPendingPluginWork() {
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
	if a.pluginManager == nil || a.pluginBusy || a.hasActivePluginTasks() {
		return
	}
	a.pluginBusy = true
	a.pluginErrStage = ""
	a.pluginFailedAction = nil
	if message != "" {
		a.pluginMessage = "正在准备安装插件…"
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
			a.pluginMessage = message
			a.pluginErrStage = ""
			a.pluginFailedAction = nil
			switch {
			case errors.Is(err, plugins.ErrNoPluginUpdate):
				a.pluginMessage = "未找到比当前版本更新的插件"
			case errors.Is(err, context.Canceled):
				a.pluginMessage = "已取消安装，可重试或安装本地 ZIP"
			case errors.Is(err, plugins.ErrDownloadStalled):
				a.pluginErrStage = pluginStageLabel(failedStage)
				a.pluginFailedAction = retryAction
				a.pluginMessage = fmt.Sprintf("%s失败：下载停滞超时（30 秒无新数据），已保留断点进度，请检查网络或代理后重试", a.pluginErrStage)
			case errors.Is(err, context.DeadlineExceeded):
				a.pluginErrStage = pluginStageLabel(failedStage)
				a.pluginFailedAction = retryAction
				a.pluginMessage = fmt.Sprintf("%s超时，请检查系统代理或配置手动代理后重试，或下载插件 ZIP 后本地安装", a.pluginErrStage)
			case err != nil:
				a.pluginErrStage = pluginStageLabel(failedStage)
				a.pluginFailedAction = retryAction
				a.pluginMessage = fmt.Sprintf("%s失败：%s", a.pluginErrStage, err.Error())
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
	if a.pluginBusy || a.isPluginTaskRunning(id) || a.pluginManager == nil || !a.pluginManager.Enabled(id) || !a.hasPluginClient(id) {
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
