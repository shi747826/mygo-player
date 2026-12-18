package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"mygo-player/internal/catalog"
	"mygo-player/internal/plugins"
	"mygo-player/internal/webplayer"
	"mygo-player/pluginapi"
)

type app struct {
	sourceSearch                              map[string]string
	navHistory, navForward                    []pageRoute
	searchedQuery                             string
	searchBox                                 ui.Handle
	pluginHostMu                              sync.RWMutex
	pluginManager                             *plugins.Manager
	pluginClients                             map[string]*plugins.Client
	pluginMessage                             string
	client                                    *catalog.Client
	source                                    string
	sourceStores                              map[string]*catalog.Client
	activeMedia                               *preparedEpisode
	pluginPath                                string
	pluginUpdateID, pluginUpdateLink          string
	pluginErrStage                            string
	pluginFailedAction                        func()
	pluginBusy                                bool
	pluginTasksMu                             sync.RWMutex
	pluginTasks                               map[string]*pluginUpdateTask
	uiUpdateMu                                sync.Mutex
	pluginUpdateRunner                        func(ctx context.Context, id, input, tag string, progress func(plugins.DownloadProgress)) error
	playerUpdateRunner                        func(ctx context.Context, onProgress func(downloaded, total int64)) error
	relaunchFunc                              func()
	showPluginInstall                         bool
	showProxySettings                         bool
	manualProxy                               string
	proxyInput                                string
	pluginExpandedID                          string
	pluginConfirmUninstallID                  string
	pluginVersionBusy                         map[string]bool
	pluginVersionList                         map[string][]plugins.ReleaseInfo
	pluginVersionErr                          map[string]string
	checkingAllUpdates                        bool
	libraryFilter                             string
	favoriteSort                              string
	confirmClearHistory                       bool
	accountStatusError                        bool
	searchHistory                             []string
	detailEpisodeScroll                       ui.ScrollState
	detailEpisodeScrollPending                bool
	detailEpisodeScrollSeries                 string
	aggregatedSearchMode                      bool
	aggregatedSearchBusy                      bool
	aggregatedSearchGroups                    []aggregatedSearchGroup
	crossSourceHistoryMode                    bool
	crossSourceHistory                        []crossSourceHistoryItem
	pluginInstallCancel                       context.CancelFunc
	accShelfCancel                            context.CancelFunc
	hgSortSel                                 int
	hgSort                                    string
	sidebarCollapsed                          bool
	win                                       *mygo.Window
	ctx                                       context.Context
	cancel                                    context.CancelFunc
	listCancel, detailCancel, playCancel      context.CancelFunc
	prefetchCancel                            context.CancelFunc
	prefetchGen                               int
	listID, detailID, playID                  int
	page, query, channel, cursor              string
	channelSel                                int
	items                                     []catalog.Series
	hasMore, busy, detailBusy, preparing      bool
	canResetDevice, resetting, autoResetTried bool
	resetMu                                   sync.Mutex
	resetDone                                 chan struct{}
	resetErr                                  error
	prefetching                               bool
	message, playMessage                      string
	detailMessage                             string
	listScroll                                ui.ScrollState
	selected                                  catalog.Series
	episodes                                  []catalog.Episode
	seasons                                   []catalog.Series
	playingSeries                             catalog.Series
	playingEpisode                            catalog.Episode
	playingEpisodes                           []catalog.Episode
	library                                   catalog.Library
	player                                    *webplayer.Player
	playerFocusPending                        bool
	quality                                   string
	qualityChosen                             bool
	qualities                                 []string
	autoplay, pinned, portrait                bool
	switchingEpisode                          bool
	awaitingMedia                             bool
	switchIssued                              bool
	switchAwaitStarted                        time.Time
	fullscreenVideo                           bool
	windowButtonsDark                         bool
	windowFullscreen                          bool
	normalWidth, normalHeight                 int
	volume, rate                              float64
	resume                                    float64
	resumePending, observedPlaying            bool
	resumeIssued                              bool
	resumeStarted                             time.Time
	endedHandled                              bool
	lastSave                                  time.Time
	episodeCache                              *episodeCache
	episodeCacheKey                           string
	episodeCacheAhead                         int
	episodeDurationKnown                      bool
	accountProfile                            accountProfile
	reservations                              []accountShelfItem
	reservationsLoaded                        bool
	reservationBusy                           bool
	reservationError                          string
	reservationCancel                         context.CancelFunc
	reservationGen                            int
	accountLoggedIn, accountBusy              bool
	accountQR                                 []byte
	accountQRImage                            *ui.Bitmap
	accountStatus                             string
	accountCancel                             context.CancelFunc
	danmakuCancel                             context.CancelFunc
	danmakuVisible                            bool
	danmakuPosition                           string
	danmakuSize                               string
	danmakuSpeed                              string
	danmakuOpacity                            int
	prefsSaved                                preferences
	prefsQueued                               preferences
	prefsDirty                                bool
	prefsTimer                                *time.Timer
	prefsMu                                   sync.Mutex
	pendingRelease                            *time.Timer
	pendingReleaseMedia                       *preparedEpisode
	progressSaveMu                            sync.Mutex
	progressSavePending                       bool
	progressSaveStore                         *catalog.Client
	progressSaveData                          catalog.Progress
	lastControlPlayer                         *webplayer.Player
	lastControlDigest                         controlConfigDigest
	danmakuNote                               string
	danmakuEpisode                            string
	accSyncNote                               string
	accShelfBusy                              bool
	calendar                                  map[string]catalog.UpcomingEntry
	calendarAt                                time.Time
	calendarBusy                              bool
	accountGen                                int
	dataDir                                   string
	diagnosticState                           string
	playerUpdate                              playerUpdateState
	pluginReleases                            pluginReleasesState
	closed                                    bool
	showPlayer                                bool
	covers                                    map[string]*ui.Bitmap
	coverUsed                                 map[string]int64
	coverBytes                                map[string]int64
	coverTotalBytes                           int64
	coverFailed                               map[string]time.Time
	coverSeq                                  int64
	prefetchPaused                            bool
	prefetchSeeded                            bool
	prefetchY                                 float32
	pageSize                                  int
	gridWidth                                 float32
	gridViewport                              float32
	gridContent                               float32
	renderedCards                             int
	layout                                    []int
	layoutCols, layoutListID                  int
	coverPending                              map[string]bool
	coverSlots                                chan struct{}
	smoke, smokePassed                        bool
	smokeNext                                 bool
	smokeFirstEpisode                         string
	smokeStage                                int
	smokeSeek                                 float64
}

type preparedEpisode struct {
	media      pluginapi.Media
	source     plugins.Source
	preparedAt time.Time
	released   sync.Once
}

func (p *preparedEpisode) close() {
	if p == nil || p.media.SessionID == "" || p.source == nil {
		return
	}
	p.released.Do(func() {
		source, id := p.source, p.media.SessionID
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = source.Release(ctx, id)
		}()
	})
}
func newApp(c *catalog.Client, _ any) *app {
	ctx, cancel := context.WithCancel(context.Background())
	a := &app{client: c, ctx: ctx, cancel: cancel, page: "推荐", quality: "自动", autoplay: true, volume: 0.8, rate: 1, favoriteSort: "recent", covers: map[string]*ui.Bitmap{}, coverUsed: map[string]int64{}, coverPending: map[string]bool{}, coverSlots: make(chan struct{}, 4), sourceStores: map[string]*catalog.Client{}, danmakuVisible: true, danmakuPosition: "full", danmakuSize: "medium", danmakuSpeed: "medium", danmakuOpacity: 80}
	a.prefsSaved = a.currentPreferences()
	a.refreshLibrary()
	return a
}
func (a *app) setPortrait(enabled bool) {
	if enabled == a.portrait {
		return
	}
	a.portrait = enabled
	if a.win == nil {
		return
	}
	if enabled {
		a.normalWidth, a.normalHeight = a.win.Size()
		a.win.SetMinimumSize(420, 620)
		a.win.SetSize(480, 880)
	} else {
		a.win.SetMinimumSize(900, 620)
		w, h := a.normalWidth, a.normalHeight
		if w < 900 {
			w = 1280
		}
		if h < 620 {
			h = 820
		}
		a.win.SetSize(w, h)
	}
}
func (a *app) refreshLibrary() {
	lib, e := a.client.Library()
	if e != nil {
		a.message = "读取本地记录失败"
		return
	}
	a.library = lib
}
func (a *app) loadPage(page string, more bool) {
	if a.closed {
		return
	}
	if a.listCancel != nil {
		a.listCancel()
	}
	a.cancelReservationRequest()
	if a.prefetchCancel != nil {
		a.prefetchCancel()
		a.prefetchCancel = nil
	}
	a.prefetching = false
	a.prefetchPaused = false
	a.prefetchSeeded = false
	a.pageSize = a.targetPageSize()
	a.prefetchY = 0
	a.prefetchGen++
	a.listScroll = ui.ScrollState{}
	a.clearPreloads()
	a.showPlayer = false
	if a.player != nil {
		a.player.Pause()
		a.saveProgress()
	}
	a.setPortrait(false)
	if a.detailCancel != nil {
		a.detailCancel()
	}
	a.detailID++
	a.detailBusy = false
	a.listID++
	id := a.listID
	a.page = page
	if page == "搜索" && !more {
		a.searchedQuery = strings.TrimSpace(a.query)
	}
	a.message = ""
	a.busy = true
	cursor := ""
	if more {
		cursor = a.cursor
	} else {
		a.items = nil
		a.cursor = ""
		a.hasMore = false
	}
	query, channel := strings.TrimSpace(a.query), a.channel
	if page == "搜索" {
		query = a.searchedQuery
	}
	source := a.sourceAPI()
	sortValue, pageSize := a.hgSort, a.pageSizeOr(24)
	ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
	a.listCancel = cancel
	if page == "预约" {
		cancel()
		a.busy = false
		a.selected = catalog.Series{}
		a.episodes = nil
		if a.sourceHas("reservations") {
			a.loadReservations()
		}
		return
	}
	if page == "账号" || page == "插件" {
		// 账号页只呈现登录状态，不发起目录请求。
		cancel()
		a.busy = false
		a.items = nil
		return
	}
	if page == "收藏" || page == "历史" {
		cancel()
		a.confirmClearHistory = false
		a.refreshStore()
		a.items = libraryItemsSorted(a.library, page, a.libraryFilter, a.favoriteSort)
		if page == "历史" && a.crossSourceHistoryMode {
			a.crossSourceHistory = a.crossSourceHistoryItems(a.libraryFilter)
		}
		a.busy = false
		return
	}
	if page == "搜索" && !more && a.aggregatedSearchMode && len(a.otherEnabledSources()) > 0 {
		cancel()
		a.busy = false
		a.startAggregatedSearch(query)
		return
	}
	if a.pluginManager != nil && !a.hasPluginClient(a.source) {
		cancel()
		a.busy = false
		a.page = "插件"
		return
	}
	go func() {
		defer cancel()
		trace("catalog start id=%d page=%s", id, page)
		var p catalog.Page
		var e error
		p, e = a.sourcePage(ctx, source, page, query, channel, sortValue, cursor, pageSize)
		trace("catalog finished id=%d items=%d error=%v", id, len(p.Items), e != nil)
		a.win.Update(func() {
			trace("catalog callback id=%d current=%d closed=%v", id, a.listID, a.closed)
			if a.closed || id != a.listID {
				return
			}
			a.busy = false
			if e != nil {
				a.message = friendly(e)
				if a.smoke {
					a.failSmoke("catalog request failed")
				}
				return
			}
			if a.smoke {
				fmt.Printf("SMOKE catalog: %d results\n", len(p.Items))
			}
			a.items = mergeSeries(a.items, p.Items)
			a.cursor = p.Cursor
			a.hasMore = p.HasMore && p.Cursor != "" && page != "榜单"
			if len(a.items) == 0 {
				a.message = "暂时没有找到短剧，试试其他关键词。"
			}
			if a.smoke && len(a.items) > 0 {
				a.selectSeries(a.items[0], true)
			}
		})
	}()
}

// prefetch quietly loads the next two pages before the user scrolls into
// them, so the feed keeps scrolling without a gap or a 加载更多 wait. It
// appends when ready and re-arms while more remains.
func (a *app) prefetch() {
	if a.prefetching || a.busy || !a.hasMore || a.cursor == "" || a.closed || a.prefetchPaused {
		return
	}
	// 追加内容后滚动指标可能还是旧的，若用户没有实际继续下滑，
	// 就不要再触发下一批，否则几批会在同一位置连续落地，看起来像一次性多出上百条。
	if a.prefetchSeeded && a.listScroll.Y == a.prefetchY {
		return
	}
	a.prefetchSeeded = true
	a.prefetchY = a.listScroll.Y
	if a.prefetchCancel != nil {
		a.prefetchCancel()
	}
	a.prefetching = true
	a.prefetchGen++
	gen := a.prefetchGen
	page, query, channel := a.page, strings.TrimSpace(a.query), a.channel
	if page == "搜索" {
		query = a.searchedQuery
	}
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	a.prefetchCancel = cancel
	listID := a.listID
	source := a.sourceAPI()
	sortValue, pageSize := a.hgSort, a.pageSizeOr(24)
	cursorStart := a.cursor
	go func() {
		defer cancel()
		var all []catalog.Series
		failed := false
		cursor := cursorStart
		defer a.win.Update(func() {
			if listID == a.listID && gen == a.prefetchGen {
				a.prefetching = false
				a.prefetchCancel = nil
			}
		})
		for i := 0; i < 2 && cursor != ""; i++ {
			if ctx.Err() != nil {
				return
			}
			var p catalog.Page
			var e error
			p, e = a.sourcePage(ctx, source, page, query, channel, sortValue, cursor, pageSize)
			if e != nil {
				failed = true
				break
			}
			// cursor 必须前进，否则同一页会被反复请求。
			if p.Cursor == cursor {
				failed = true
				break
			}
			all = mergeSeries(all, p.Items)
			cursor = p.Cursor
			if !p.HasMore {
				break
			}
		}
		a.win.Update(func() {
			if a.closed || listID != a.listID || gen != a.prefetchGen {
				return
			}
			a.prefetching = false
			a.prefetchCancel = nil
			// 已经拿到的那部分先追加，不因为下一页失败就整批丢弃。
			if len(all) > 0 {
				a.items = mergeSeries(a.items, all)
				a.cursor = cursor
				a.hasMore = cursor != "" && page != "榜单"
				a.prefetchY = a.listScroll.Y
			}
			// 失败后不再原地自动重试同一页，等用户刷新或重新加载。
			if failed {
				a.prefetchPaused = true
			}
		})
	}()
}

// searchPage loads a search page and, when the server returns an
// under-filled first screen, keeps fetching following pages so the user
// does not have to press 加载更多 for a handful of results. It also backfills
// covers, which the search endpoint omits, from the series detail endpoint.
func (a *app) searchPage(ctx context.Context, query, cursor string) (catalog.Page, error) {
	page, err := a.sourceAPI().Search(ctx, query, cursor)
	if err != nil {
		return page, err
	}
	// First page only: keep pulling until the screen is reasonably filled.
	const bareScreen = 18
	const maxAutoPages = 6
	if cursor == "" {
		pulled := 1
		for page.HasMore && len(page.Items) < bareScreen && pulled < maxAutoPages {
			if ctx.Err() != nil {
				break
			}
			next, err := a.sourceAPI().Search(ctx, query, page.Cursor)
			if err != nil {
				break
			}
			page.Items = mergeSeries(page.Items, next.Items)
			page.Cursor = next.Cursor
			page.HasMore = next.HasMore
			pulled++
		}
	}
	_ = a.backfillCovers(ctx, page.Items)
	return page, nil
}

// backfillCovers fills missing Cover URLs on the in-memory items using the
// series-detail batch endpoint. Failures are ignored so search still works
// without art; those cards show their placeholder.
func (a *app) backfillCovers(ctx context.Context, items []catalog.Series) error {
	var missing []string
	for _, s := range items {
		if s.Cover == "" && s.ID != "" {
			missing = append(missing, s.ID)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	covers, err := a.sourceAPI().Covers(ctx, missing)
	if err != nil {
		return err
	}
	for i := range items {
		if items[i].Cover == "" {
			if c, ok := covers[items[i].ID]; ok {
				items[i].Cover = c
			}
		}
	}
	return nil
}
func libraryItems(lib catalog.Library, page, query string) []catalog.Series {
	return libraryItemsSorted(lib, page, query, "title")
}

func libraryItemsSorted(lib catalog.Library, page, query, favSort string) []catalog.Series {
	out := []catalog.Series{}
	q := strings.ToLower(strings.TrimSpace(query))
	if page == "收藏" {
		for _, s := range lib.Favorites {
			if q == "" || strings.Contains(strings.ToLower(s.Title), q) {
				out = append(out, s)
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if favSort == "recent" {
				ai, aj := out[i].AddedAt, out[j].AddedAt
				if !ai.Equal(aj) {
					return ai.After(aj)
				}
			}
			if out[i].Title != out[j].Title {
				return out[i].Title < out[j].Title
			}
			return out[i].ID < out[j].ID
		})
	} else {
		ps := []catalog.Progress{}
		for _, p := range lib.History {
			if q == "" || strings.Contains(strings.ToLower(p.Series.Title), q) {
				ps = append(ps, p)
			}
		}
		sort.Slice(ps, func(i, j int) bool { return ps[i].UpdatedAt.After(ps[j].UpdatedAt) })
		for _, p := range ps {
			out = append(out, p.Series)
		}
	}
	return out
}

func (a *app) refreshLibraryView() {
	a.refreshStore()
	if a.page == "收藏" || a.page == "历史" {
		a.items = libraryItemsSorted(a.library, a.page, a.libraryFilter, a.favoriteSort)
		if a.page == "历史" && a.crossSourceHistoryMode {
			a.crossSourceHistory = a.crossSourceHistoryItems(a.libraryFilter)
		}
	}
}

func (a *app) deleteHistoryItem(seriesID string) {
	if a.store() == nil || strings.TrimSpace(seriesID) == "" {
		return
	}
	if err := a.store().DeleteHistory(seriesID); err != nil {
		a.message = "删除观看历史失败"
		a.showErrorToast("删除观看历史失败")
		return
	}
	a.refreshLibraryView()
	a.showToast("已删除该条观看历史")
}

func (a *app) clearHistory() {
	if a.store() == nil {
		return
	}
	a.confirmClearHistory = false
	if err := a.store().ClearHistory(); err != nil {
		a.message = "清空观看历史失败"
		a.showErrorToast("清空观看历史失败")
		return
	}
	a.refreshLibraryView()
	a.showToast("已清空观看历史")
}

func (a *app) startAggregatedSearch(query string) {
	query = strings.TrimSpace(query)
	if query == "" || a.pluginManager == nil || a.win == nil || a.closed {
		a.aggregatedSearchGroups = nil
		a.aggregatedSearchBusy = false
		return
	}
	if a.listCancel != nil {
		a.listCancel()
	}
	a.listID++
	id := a.listID
	ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
	a.listCancel = cancel
	a.aggregatedSearchBusy = true
	a.aggregatedSearchGroups = nil

	var sources []struct {
		ID, Name string
		Client   plugins.Source
	}
	a.pluginHostMu.RLock()
	for _, m := range a.pluginManager.Manifests() {
		if !a.pluginManager.Enabled(m.ID) {
			continue
		}
		if cli := a.pluginClients[m.ID]; cli != nil {
			sources = append(sources, struct {
				ID, Name string
				Client   plugins.Source
			}{ID: m.ID, Name: m.Name, Client: cli})
		}
	}
	a.pluginHostMu.RUnlock()
	pageSize := a.pageSizeOr(24)

	go func() {
		defer cancel()
		groups := runAggregatedSearch(ctx, sources, query, pageSize)
		a.win.Update(func() {
			if a.closed || id != a.listID {
				return
			}
			a.aggregatedSearchBusy = false
			a.aggregatedSearchGroups = groups
		})
	}()
}

func (a *app) openSeriesFromSource(sourceID string, s catalog.Series, play bool) {
	if sourceID != "" && sourceID != a.source && a.pluginManager != nil && a.pluginManager.Enabled(sourceID) && a.hasPluginClient(sourceID) {
		if err := a.ensureSourceStore(sourceID); err == nil {
			a.pluginHostMu.Lock()
			a.source = sourceID
			a.pluginHostMu.Unlock()
			a.refreshStore()
		}
	}
	a.selectSeries(s, play)
}

func (a *app) deleteHistoryFromSource(sourceID, seriesID string) {
	if sourceID == "" || sourceID == a.source {
		a.deleteHistoryItem(seriesID)
		return
	}
	if err := a.ensureSourceStore(sourceID); err != nil {
		a.showErrorToast("删除观看历史失败")
		return
	}
	store := a.sourceStores[sourceID]
	if store == nil {
		return
	}
	if err := store.DeleteHistory(seriesID); err != nil {
		a.showErrorToast("删除观看历史失败")
		return
	}
	a.crossSourceHistory = a.crossSourceHistoryItems(a.libraryFilter)
	a.showToast("已删除该条观看历史")
}

func (a *app) otherEnabledSources() []plugins.Manifest {
	if a.pluginManager == nil {
		return nil
	}
	var out []plugins.Manifest
	for _, m := range a.pluginManager.Manifests() {
		if m.ID != a.source && a.pluginManager.Enabled(m.ID) && a.hasPluginClient(m.ID) {
			out = append(out, m)
		}
	}
	return out
}

func (a *app) searchInOtherSource(sourceID, query string) {
	query = strings.TrimSpace(query)
	if sourceID == "" || query == "" {
		return
	}
	if a.fullscreenVideo {
		a.exitFullscreen()
	}
	a.windowFullscreen = false
	a.showPlayer = false
	a.setPortrait(false)
	a.rememberRoute(pageRoute{Source: sourceID, Page: "搜索", Query: query})
	a.switchPluginToPage(sourceID, "搜索", query)
}

func (a *app) cyclePlaybackQuality() {
	if len(a.qualities) < 2 {
		return
	}
	idx := -1
	for i, q := range a.qualities {
		if q == a.quality {
			idx = i
			break
		}
	}
	next := a.qualities[(idx+1)%len(a.qualities)]
	a.clearPreloads()
	a.quality = next
	a.qualityChosen = true
	a.savePrefs()
	a.changeQuality()
}

func (a *app) openEpisodesFromPlayer() {
	if a.playingSeries.ID == "" {
		return
	}
	if a.fullscreenVideo {
		a.exitFullscreen()
	}
	a.windowFullscreen = false
	a.setPortrait(false)
	a.selectSeries(a.playingSeries, false)
}

func (a *app) recordSearchHistory(q string) {
	q = strings.TrimSpace(q)
	if q == "" {
		return
	}
	next := make([]string, 0, min(15, len(a.searchHistory)+1))
	next = append(next, q)
	lower := strings.ToLower(q)
	for _, old := range a.searchHistory {
		if strings.ToLower(strings.TrimSpace(old)) == lower {
			continue
		}
		next = append(next, old)
		if len(next) >= 15 {
			break
		}
	}
	a.searchHistory = next
	a.savePrefs()
}

func (a *app) clearSearchHistory() {
	if len(a.searchHistory) == 0 {
		return
	}
	a.searchHistory = nil
	a.savePrefs()
}

func (a *app) canGoBack() bool {
	return a.fullscreenVideo || a.windowFullscreen || a.showPlayer || a.selected.ID != "" || len(a.navHistory) > 0
}

func (a *app) canGoForward() bool {
	return len(a.navForward) > 0
}

func (a *app) defaultEpisodeIndex(seriesID string, eps []catalog.Episode) int {
	if len(eps) == 0 {
		return -1
	}
	// Prefer currently playing episode if same series.
	if a.playingSeries.ID == seriesID && a.playingEpisode.ID != "" {
		for i, ep := range eps {
			if ep.ID == a.playingEpisode.ID {
				return i
			}
		}
	}
	// Otherwise prefer last watched episode in history.
	if p, ok := a.library.History[seriesID]; ok {
		for i, ep := range eps {
			if ep.ID == p.Episode.ID || (p.Episode.Number > 0 && ep.Number == p.Episode.Number) {
				return i
			}
		}
	}
	return 0
}
func mergeSeries(old, more []catalog.Series) []catalog.Series {
	seen := map[string]bool{}
	out := make([]catalog.Series, 0, len(old)+len(more))
	for _, s := range append(append([]catalog.Series{}, old...), more...) {
		if s.ID != "" && !seen[s.ID] {
			seen[s.ID] = true
			out = append(out, s)
		}
	}
	return out
}
func (a *app) selectSeries(s catalog.Series, play bool) {
	if a.detailCancel != nil {
		a.detailCancel()
	}
	a.detailID++
	id := a.detailID
	// 直接播放时不打开详情面板：否则右侧面板会先弹出来挤压列表，几秒后
	// 才进入播放器。详情只在「选集」路径打开。
	if !play {
		a.selected = s
		a.detailEpisodeScroll = ui.ScrollState{}
		a.detailEpisodeScrollSeries = s.ID
		a.detailEpisodeScrollPending = true
	}
	a.episodes = nil
	a.seasons = nil
	a.detailBusy = true
	a.detailMessage = ""
	a.message = ""
	if play && s.Title != "" {
		a.message = "正在加载《" + s.Title + "》…"
	}
	ctx, cancel := context.WithTimeout(a.ctx, 90*time.Second)
	a.detailCancel = cancel
	source := a.sourceAPI()
	go func() {
		defer cancel()
		type episodesResult struct {
			detail catalog.Series
			eps    []catalog.Episode
			err    error
		}
		epCh := make(chan episodesResult, 1)
		seasonCh := make(chan []catalog.Series, 1)
		go func() {
			detail, eps, err := source.Detail(ctx, s.ID)
			epCh <- episodesResult{detail, eps, err}
		}()
		go func() {
			seasons, _ := source.Seasons(ctx, s.ID)
			seasonCh <- seasons
		}()
		epRes := <-epCh
		var seasons []catalog.Series
		select {
		case seasons = <-seasonCh:
		case <-ctx.Done():
		}
		a.win.Update(func() {
			if a.closed || id != a.detailID {
				return
			}
			a.detailBusy = false
			if epRes.err != nil {
				a.detailMessage = friendly(epRes.err)
				if play {
					a.message = a.detailMessage
				}
				if a.smoke {
					a.failSmoke("episode list failed")
				}
				return
			}
			if a.smoke {
				fmt.Printf("SMOKE episodes: %d\n", len(epRes.eps))
			}
			// 详情结果是发布状态与集数的权威来源；标题/季号沿用列表或收藏
			// 传入的展示值，避免多季场景被详情里的默认值覆盖。
			merged := epRes.detail
			if s.Title != "" {
				merged.Title = s.Title
			}
			if s.Season > 0 {
				merged.Season = s.Season
			}
			if merged.Cover == "" {
				merged.Cover = s.Cover
			}
			a.episodes = epRes.eps
			a.seasons = seasons
			if !play {
				a.selected = merged
				a.detailEpisodeScrollSeries = merged.ID
				a.detailEpisodeScrollPending = true
			}
			switch {
			case merged.ReleaseState == catalog.ReleaseUpcoming:
				a.detailMessage = upcomingText(merged.ReleaseNote)
				if play {
					a.message = a.detailMessage
				}
				// 角标只说「更新至0集」时，用日历里的真实上线时间补强。
				a.applyCalendarHint(id, merged.ID)
			case len(epRes.eps) == 0:
				a.detailMessage = "分集暂不可用，请稍后再试"
				if play {
					a.message = a.detailMessage
				}
				// 用上新日历做第二重证据：日历预告了上线时间才改判待上线。
				a.applyCalendarHint(id, merged.ID)
			}
			if play && len(epRes.eps) > 0 {
				a.message = ""
				idx, pos := resumeTarget(a.library, s.ID, epRes.eps)
				playing := merged
				if s.Title != "" {
					playing.Title = s.Title
				}
				a.startEpisode(playing, epRes.eps, idx, pos)
			}
		})
	}()
}

// upcomingText 给出待上线说明。服务端角标形如「更新至0集」时读起来别扭，
// 统一换成自然措辞，并保留「可能」的余地：零分集也可能因地区限制导致。
func upcomingText(note string) string {
	note = strings.TrimSpace(note)
	if note == "" || strings.Contains(note, "0集") || strings.Contains(note, "0 集") {
		return "这一季暂无可用分集，可能尚未上线"
	}
	return note
}

func resumeTarget(lib catalog.Library, id string, eps []catalog.Episode) (int, float64) {
	p, ok := lib.History[id]
	if ok {
		for i, e := range eps {
			if e.ID == p.Episode.ID {
				return i, math.Max(0, p.Position)
			}
		}
	}
	return 0, 0
}
func (a *app) startEpisode(s catalog.Series, eps []catalog.Episode, idx int, pos float64) {
	a.startEpisodeWithMode(s, eps, idx, pos, true)
}
func (a *app) startEpisodeWithMode(s catalog.Series, eps []catalog.Episode, idx int, pos float64, playWhenReady bool) {
	if idx < 0 || idx >= len(eps) || a.closed {
		return
	}
	if a.detailCancel != nil {
		a.detailCancel()
	}
	a.detailID++
	a.detailBusy = false
	// A new episode in the same series reuses the mounted WebView so fullscreen
	// survives and the previous frame stays visible until the next one decodes.
	switching := a.player != nil && a.playingSeries.ID == s.ID
	if switching || (a.playingSeries.ID != "" && a.playingSeries.ID == s.ID) {
		a.beginEpisodeSwitch()
	} else {
		a.stopPlayer()
	}
	a.switchingEpisode = switching
	a.awaitingMedia = true
	a.switchIssued = false
	a.switchAwaitStarted = time.Now()
	a.showPlayer = true
	a.canResetDevice = false
	a.autoResetTried = false
	a.playID++
	id := a.playID
	a.playingSeries = s
	a.playingEpisodes = append([]catalog.Episode{}, eps...)
	a.playingEpisode = eps[idx]
	a.endedHandled = false
	a.observedPlaying = false
	ep := eps[idx]

	// Foreground and background use the same worker, including an in-flight
	// preload selected before its Resolve completes.
	cache := a.ensureEpisodeCache()
	ahead := a.currentEpisodeCacheAhead()
	window := a.episodeWindow(ahead)
	if prep := cache.takeReady(ep.ID, window); prep != nil {
		a.preparing = false
		a.playMessage = ""
		a.adoptMedia(id, prep, pos, playWhenReady)
		return
	}
	a.preparing = true
	a.playMessage = "正在准备视频…"
	ctx, cancel := context.WithCancel(a.ctx)
	a.playCancel = cancel
	win := a.win
	cache.selectEpisode(ctx, ep.ID, window, func(prep *preparedEpisode, err error) {
		if win == nil {
			if prep != nil {
				prep.close()
			}
			return
		}
		win.Update(func() {
			if a.closed || id != a.playID || ctx.Err() != nil {
				if prep != nil {
					prep.close()
				}
				return
			}
			if err != nil {
				a.playError(id, err)
				return
			}
			a.adoptMedia(id, prep, pos, playWhenReady)
		})
	})
}

// beginEpisodeSwitch pauses the mounted player and forgets per-episode state
// without destroying it; adoptMedia then swaps the media inside that WebView.
func (a *app) beginEpisodeSwitch() {
	if a.playCancel != nil {
		a.playCancel()
		a.playCancel = nil
	}
	if a.danmakuCancel != nil {
		a.danmakuCancel()
		a.danmakuCancel = nil
	}
	a.releasePreviousMedia(nil, false)
	a.saveProgress()
	if a.player != nil {
		a.player.BeginSourceSwitch()
		a.player.SetDanmaku(nil)
	}
	a.resumePending = false
	a.observedPlaying = false
	a.preparing = false
	a.endedHandled = false
	a.episodeDurationKnown = false
}

// retryablePlayback reports whether resolving the same episode once more can
// plausibly succeed; access restrictions and cancelled work cannot.
func retryablePlayback(err error) bool {
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
		!errors.Is(err, pluginapi.ErrAnonymousLimited) && !errors.Is(err, pluginapi.ErrAuthRequired) &&
		!errors.Is(err, pluginapi.ErrContentUnavailable) && !errors.Is(err, pluginapi.ErrDRMProtected) &&
		!errors.Is(err, pluginapi.ErrUnsupported) && !errors.Is(err, pluginapi.ErrNotFound) &&
		!errors.Is(err, pluginapi.ErrProtocol) && !errors.Is(err, pluginapi.ErrInvalidOptions) &&
		!errors.Is(err, plugins.ErrWorkerExited)
}

// All sources enter the same native playback, quality, controls and episode flow.
func (a *app) adoptMedia(id int, prep *preparedEpisode, pos float64, playWhenReady bool) {
	if a.closed || id != a.playID {
		prep.close()
		return
	}
	switching := a.switchingEpisode && a.player != nil
	var p *webplayer.Player
	if switching {
		p = a.player
		if !p.SwitchSource(prep.media.URL, time.Duration(pos*float64(time.Second))) {
			_ = p.Close()
			a.player = nil
			if a.activeMedia != nil {
				a.activeMedia.close()
				a.activeMedia = nil
			}
			switching = false
			p = nil
		} else {
			a.switchIssued = true
		}
	}
	if !switching {
		var err error
		p, err = webplayer.OpenURLInWindow(a.win, prep.media.URL, a.playerChanged)
		if err != nil {
			prep.close()
			a.awaitingMedia = false
			a.switchingEpisode = false
			a.preparing = false
			a.playMessage = "系统无法打开视频，请检查媒体组件和解码支持。"
			if a.smoke {
				a.failSmoke("native video open failed")
			}
			return
		}
		a.playerFocusPending = true
	}
	previous := a.activeMedia
	a.activeMedia = prep
	if previous != nil && previous != prep {
		a.releasePreviousMedia(previous, switching)
	}
	a.player = p
	// A swapped source keeps reporting the previous episode until the new
	// generation has metadata; advancePlayback clears this flag then.
	a.awaitingMedia = switching
	a.switchAwaitStarted = time.Now()
	a.switchingEpisode = false
	a.qualities = []string{"自动"}
	for _, q := range prep.media.Qualities {
		if q != "" && !contains(a.qualities, q) {
			a.qualities = append(a.qualities, q)
		}
	}
	if !a.qualityChosen {
		a.quality = highestQuality(a.qualities, prep.media.Definition)
	}
	if !a.awaitingMedia {
		a.preparing = false
		a.playMessage = ""
	}
	a.resume = pos
	a.resumePending = pos > 0
	a.resumeIssued = false
	a.lastSave = time.Now()
	p.SetVolume(a.volume)
	p.SetRate(a.rate)
	if a.showPlayer && playWhenReady {
		p.Play()
	} else {
		p.Pause()
	}
	a.preloadNext()
	a.startDanmakuLoad(p, a.playingSeries.ID, a.playingEpisode.ID)
}
func contains(xs []string, s string) bool {
	for _, v := range xs {
		if v == s {
			return true
		}
	}
	return false
}

// preloadNext maintains a bounded window independently of playback generations.
func (a *app) preloadNext() {
	if a.closed || a.player == nil || !a.autoplay {
		return
	}
	a.ensureEpisodeCache()
	if !a.episodeDurationKnown && !a.awaitingMedia && a.player.Ready() {
		if dur := a.player.Duration(); dur > 0 {
			a.episodeDurationKnown = true
			a.episodeCacheAhead = episodeCacheAheadForDuration(dur)
		}
	}
	a.updateEpisodeWindow()
}

// resolveQuality treats an auto-selected label as automatic; only an explicit
// user choice pins a quality, so a cache never churns when auto picks highest.
func (a *app) resolveQuality() string {
	if a.qualityChosen && a.quality != "自动" {
		return a.quality
	}
	return ""
}

func (a *app) ensureEpisodeCache() *episodeCache {
	quality := a.resolveQuality()
	key := a.source + "\x00" + a.playingSeries.ID + "\x00" + quality
	if a.episodeCache == nil || key != a.episodeCacheKey {
		a.clearPreloads()
		cache := newEpisodeCache(a.ctx, a.sourceAPI(), quality)
		win := a.win
		cache.mu.Lock()
		cache.onChange = func() {
			if win != nil {
				win.Update(func() {
					if !a.closed && a.episodeCache == cache {
						win.Invalidate()
					}
				})
			}
		}
		cache.mu.Unlock()
		a.episodeCache = cache
		a.episodeCacheKey = key
	}
	return a.episodeCache
}

// episodeWindow is only the forward buffer. The selected episode is protected
// separately by its foreground request, so it is never background-resolved
// twice after adoption.
func (a *app) episodeWindow(ahead int) []string {
	ids := make([]string, 0, ahead)
	for i, ep := range a.playingEpisodes {
		if ep.ID == a.playingEpisode.ID {
			end := min(len(a.playingEpisodes), i+1+ahead)
			for _, next := range a.playingEpisodes[i+1 : end] {
				ids = append(ids, next.ID)
			}
			break
		}
	}
	return ids
}

func (a *app) currentEpisodeCacheAhead() int {
	if !a.autoplay {
		return 0
	}
	if a.episodeCacheAhead > 0 {
		return a.episodeCacheAhead
	}
	a.episodeCacheAhead = episodeCacheAheadInitial
	return a.episodeCacheAhead
}

// syncEpisodeCacheDuration updates the dynamic prefetch window once the current
// episode reports its actual duration, avoiding redundant window updates when
// the computed size is unchanged.
func (a *app) syncEpisodeCacheDuration(d time.Duration) {
	if d <= 0 {
		return
	}
	a.episodeDurationKnown = true
	nextAhead := episodeCacheAheadForDuration(d)
	if nextAhead == a.episodeCacheAhead {
		return
	}
	a.episodeCacheAhead = nextAhead
	if a.autoplay && a.episodeCache != nil {
		a.updateEpisodeWindow()
	}
}

func (a *app) updateEpisodeWindow() {
	if a.episodeCache == nil {
		return
	}
	a.episodeCache.setWindow(a.episodeWindow(a.currentEpisodeCacheAhead()))
}

func (a *app) episodeCacheProgress() string {
	if a.episodeCache == nil || !a.autoplay {
		return ""
	}
	ready, total, flight := a.episodeCache.status()
	if total == 0 {
		return ""
	}
	text := fmt.Sprintf("缓存 %d/%d 集", ready, total)
	for _, ep := range a.playingEpisodes {
		if ep.ID == flight {
			return fmt.Sprintf("%s · 准备第 %d 集", text, ep.Number)
		}
	}
	return text
}

// playError runs on the UI thread, like adoptMedia.
func (a *app) playError(id int, e error) {
	if a.closed || id != a.playID {
		return
	}
	a.preparing = false
	a.awaitingMedia = false
	a.playMessage = friendly(e)
	// 只有匿名设备被限制时，换一台设备才有意义。
	a.canResetDevice = errors.Is(e, pluginapi.ErrAnonymousLimited) && a.sourceHas("resetDevice")
	if a.smoke {
		a.failSmoke("playback preparation failed: " + friendly(e) + " [" + e.Error() + "]")
	}
}
func (a *app) openLocal(path string) {
	a.showPlayer = true
	a.stopPlayer()
	p, e := webplayer.Open(path, a.playerChanged)
	if e != nil {
		a.playMessage = "无法打开测试视频"
		if a.smoke {
			a.failSmoke("local media open failed")
		}
		return
	}
	a.player = p
	a.playerFocusPending = true
	// 本地验证视频同样沿用已保存的音量与倍速，避免状态回报把设置改回去。
	p.SetVolume(a.volume)
	p.SetRate(a.rate)
	p.Play()
	a.playingSeries = catalog.Series{Title: "本地视频验证"}
	a.playingEpisode = catalog.Episode{Title: "测试视频", Number: 1}
	a.lastSave = time.Now()
	a.endedHandled = false
	if a.win != nil {
		a.win.Invalidate()
	}
}
func (a *app) jump(delta int) {
	for i, e := range a.playingEpisodes {
		if e.ID == a.playingEpisode.ID {
			a.startEpisode(a.playingSeries, a.playingEpisodes, i+delta, 0)
			return
		}
	}
}

// deviceRotating 报告是否有换设备正在进行，用于避免主流程重复触发。
func (a *app) deviceRotating() bool {
	a.resetMu.Lock()
	defer a.resetMu.Unlock()
	return a.resetDone != nil
}

// rotateDevice 换一台匿名设备，并保证同一时间只有一次注册在飞：
// 预加载和主播放同时遇到空响应时，共用同一次结果，不会连续注册好几台。
func (a *app) rotateDevice(ctx context.Context) error {
	a.resetMu.Lock()
	if a.resetDone != nil {
		ch := a.resetDone
		a.resetMu.Unlock()
		select {
		case <-ch:
			a.resetMu.Lock()
			err := a.resetErr
			a.resetMu.Unlock()
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ch := make(chan struct{})
	a.resetDone = ch
	a.resetMu.Unlock()

	err := a.sourceAPI().ResetDevice(ctx)

	a.resetMu.Lock()
	a.resetErr = err
	a.resetDone = nil
	a.resetMu.Unlock()
	close(ch)
	return err
}

// resetDeviceAndRetry 丢弃当前匿名设备、注册一台新设备，再重试当前分集。
// 用于服务端对匿名设备限流后的手动换一台。
func (a *app) resetDeviceAndRetry() {
	if a.resetting || a.closed {
		return
	}
	a.stopPlayer()
	a.clearPreloads()
	a.playID++
	id := a.playID
	a.resetting = true
	a.canResetDevice = false
	a.playMessage = "正在更换匿名设备…"
	a.preparing = true
	if a.win != nil {
		a.win.Invalidate()
	}
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	a.playCancel = cancel
	go func() {
		defer cancel()
		err := a.rotateDevice(ctx)
		if a.win == nil {
			return
		}
		a.win.Update(func() {
			if a.closed {
				return
			}
			a.resetting = false
			if id != a.playID {
				return
			}
			a.preparing = false
			if err != nil {
				a.playMessage = friendly(err)
				a.canResetDevice = true
				return
			}
			a.playMessage = ""
			a.retry()
		})
	}()
}

func (a *app) retry() {
	pos := a.effectivePosition()
	if a.player == nil && !a.resumePending {
		if p, ok := a.library.History[a.playingSeries.ID]; ok && p.Episode.ID == a.playingEpisode.ID {
			pos = p.Position
		}
	}
	if a.player != nil && a.player.Err() != nil {
		// 重试失败的分集时关闭旧播放器并清空预缓存，重新解析并建立干净的播放会话。
		a.stopPlayer()
	}
	for i, e := range a.playingEpisodes {
		if e.ID == a.playingEpisode.ID {
			a.startEpisode(a.playingSeries, a.playingEpisodes, i, pos)
			return
		}
	}
}
func (a *app) releasePreviousMedia(previous *preparedEpisode, delay bool) {
	if a.pendingRelease != nil {
		a.pendingRelease.Stop()
		a.pendingRelease = nil
	}
	if a.pendingReleaseMedia != nil {
		a.pendingReleaseMedia.close()
		a.pendingReleaseMedia = nil
	}
	if previous == nil {
		return
	}
	if !delay {
		previous.close()
		return
	}
	a.pendingReleaseMedia = previous
	a.pendingRelease = time.AfterFunc(2*time.Second, previous.close)
}

func (a *app) saveProgress() {
	if a.player == nil || !a.observedPlaying || a.playingSeries.ID == "" {
		return
	}
	pos := a.effectivePosition()
	if !validPosition(pos) {
		return
	}
	p := catalog.Progress{Series: a.playingSeries, Episode: a.playingEpisode, Position: pos, UpdatedAt: time.Now()}
	if e := a.store().SaveProgress(p); e != nil {
		a.message = "播放进度保存失败，请检查数据目录权限。"
	} else {
		a.library.History[p.Series.ID] = p
	}
	a.lastSave = time.Now()
}

func (a *app) saveProgressAsync() {
	if a.player == nil || !a.observedPlaying || a.playingSeries.ID == "" {
		return
	}
	pos := a.effectivePosition()
	if !validPosition(pos) {
		return
	}
	p := catalog.Progress{Series: a.playingSeries, Episode: a.playingEpisode, Position: pos, UpdatedAt: time.Now()}
	a.library.History[p.Series.ID] = p
	a.lastSave = time.Now()
	store := a.store()
	a.progressSaveMu.Lock()
	a.progressSaveStore = store
	a.progressSaveData = p
	if a.progressSavePending {
		a.progressSaveMu.Unlock()
		return
	}
	a.progressSavePending = true
	a.progressSaveMu.Unlock()
	go func() {
		for {
			a.progressSaveMu.Lock()
			st := a.progressSaveStore
			pr := a.progressSaveData
			a.progressSavePending = false
			a.progressSaveMu.Unlock()
			if st != nil {
				_ = st.SaveProgress(pr)
			}
			a.progressSaveMu.Lock()
			if !a.progressSavePending {
				a.progressSaveMu.Unlock()
				return
			}
			a.progressSaveMu.Unlock()
		}
	}()
}
func (a *app) effectivePosition() float64 {
	if a.resumePending {
		return a.resume
	}
	if a.player != nil {
		return a.player.Position().Seconds()
	}
	return 0
}
func (a *app) seek(pos float64) {
	if a.player == nil || !validPosition(pos) {
		return
	}
	a.resume = pos
	a.resumePending = true
	a.resumeIssued = true
	a.resumeStarted = time.Now()
	a.player.Seek(time.Duration(pos * float64(time.Second)))
}
func validPosition(v float64) bool { return v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0) }
func seekAcknowledged(pos, target float64) bool {
	return validPosition(pos) && validPosition(target) && math.Abs(pos-target) <= 2
}
func (a *app) stopPlayer() {
	a.clearPreloads()
	a.playID++
	a.playerFocusPending = false
	a.switchingEpisode = false
	a.awaitingMedia = false
	a.switchIssued = false
	if a.playCancel != nil {
		a.playCancel()
		a.playCancel = nil
	}
	if a.danmakuCancel != nil {
		a.danmakuCancel()
		a.danmakuCancel = nil
	}
	a.releasePreviousMedia(nil, false)
	a.saveProgress()
	if a.player != nil {
		a.player.Close()
		a.player = nil
	}
	if a.activeMedia != nil {
		a.activeMedia.close()
		a.activeMedia = nil
	}
	a.resumePending = false
	a.observedPlaying = false
	a.preparing = false
}

// clearPreloads drops any buffered next-episode session; used when leaving
// the player or the app so nothing keeps preparing files in the background.
func (a *app) clearPreloads() {
	if a.episodeCache != nil {
		a.episodeCache.close()
		a.episodeCache = nil
		a.episodeCacheKey = ""
	}
	a.episodeCacheAhead = 0
	a.episodeDurationKnown = false
}

// enterFullscreen expands only the video to fill the screen: it renders the
// player full-window and asks macOS to make that window fullscreen, so the
// sidebar, header and library stay out of the picture.
func (a *app) enterFullscreen() {
	if a.win == nil {
		return
	}
	a.fullscreenVideo = true
	a.win.SetFullScreen(true)
}

// exitFullscreen returns to the normal app layout and leaves macOS fullscreen.
func (a *app) exitFullscreen() {
	a.fullscreenVideo = false
	if a.win != nil {
		a.win.SetFullScreen(false)
	}
}

func (a *app) shutdown() {
	if a.closed {
		return
	}
	a.cancelReservationRequest()
	if a.accountCancel != nil {
		a.accountCancel()
		a.accountCancel = nil
	}
	a.stopPlayer()
	a.clearPreloads()
	a.flushPrefs()
	a.closed = true
	a.cancel()
	if a.pluginManager != nil {
		_ = a.pluginManager.Close()
	}
}
func (a *app) toggleFavorite(s catalog.Series) {
	added, e := a.store().ToggleFavorite(s)
	if e != nil {
		a.message = "收藏保存失败"
		a.showErrorToast("收藏保存失败")
	} else if added {
		a.showToast("已加入收藏")
	} else {
		a.showToast("已取消收藏")
	}
	a.refreshStore()
	if a.page == "收藏" {
		a.items = libraryItemsSorted(a.library, "收藏", a.libraryFilter, a.favoriteSort)
	}
}
func (a *app) playerChanged(fn func()) {
	a.win.Update(func() {
		fn()
		if !a.closed {
			a.advancePlayback()
		}
	})
}
func (a *app) tick() {
	if a.player != nil {
		a.advancePlayback()
	}
}
func (a *app) advancePlayback() {
	p := a.player
	if p == nil {
		return
	}
	if a.awaitingMedia {
		// While the next URL is still resolving there is no new generation to
		// wait for yet; only a switch that was actually issued can complete.
		if !a.switchIssued {
			return
		}
		if p.SwitchPending() && time.Since(a.switchAwaitStarted) < 20*time.Second {
			return
		}
		a.awaitingMedia = false
		if p.SwitchPending() {
			a.preparing = false
			a.playMessage = "切换剧集超时，请点选集重试或换清晰度。"
			return
		}
		a.preparing = false
		a.playMessage = ""
	}
	if e := p.Err(); e != nil {
		if msg := strings.TrimSpace(e.Error()); msg != "" {
			a.playMessage = msg
		} else {
			a.playMessage = "视频播放失败：系统可能不支持该视频编码，或网络连接已中断。可换画质后重试。"
		}
		if a.smoke {
			a.failSmoke("native decoder error")
		}
		return
	}
	if !p.Ready() {
		return
	}
	if !a.episodeDurationKnown {
		if dur := p.Duration(); dur > 0 {
			a.syncEpisodeCacheDuration(dur)
		}
	}
	// Each episode owns a new WebView. Give it the keyboard once it has
	// mounted and is ready, so auto-advance does not require another click.
	if a.playerFocusPending && a.showPlayer && a.win != nil && a.win.IsFocused() {
		a.playerFocusPending = false
		p.Focus()
	}
	if rate := p.Rate(); rate > 0 {
		a.rate = rate
		if v := p.Volume(); v > 0 || a.volume == 0 {
			a.volume = v
		}
		a.savePrefs()
	}
	if a.resumePending {
		if !a.resumeIssued {
			if duration := p.Duration().Seconds(); duration > 0 && a.resume >= duration-2 {
				a.resume = 0
			}
			p.Seek(time.Duration(a.resume * float64(time.Second)))
			a.resumeIssued = true
			a.resumeStarted = time.Now()
			return
		}
		if !seekAcknowledged(p.Position().Seconds(), a.resume) {
			if time.Since(a.resumeStarted) > 15*time.Second {
				a.playMessage = "未能恢复播放进度，请重试播放；原观看记录已保留。"
			}
			return
		}
		a.resumePending = false
		if a.smoke {
			fmt.Printf("SMOKE resume acknowledged: %.1fs\n", p.Position().Seconds())
		}
	}
	if p.Position().Seconds() > 0.2 {
		a.observedPlaying = true
	}
	if time.Since(a.lastSave) >= 5*time.Second {
		a.saveProgressAsync()
	}
	if a.smoke {
		pos := p.Position().Seconds()
		if a.smokeStage == 0 && pos > 2 {
			a.smokeSeek = math.Min(12, p.Duration().Seconds()/2)
			p.Seek(time.Duration(a.smokeSeek * float64(time.Second)))
			if a.smokeNext {
				// The reported double-speed regression only shows up across an
				// episode switch: video.load() resets playbackRate unless the
				// page reapplies it, so the smoke run sets 2x before advancing.
				a.rate = 2
				p.SetRate(a.rate)
			}
			p.Play()
			a.smokeStage = 1
		}
		if a.smokeStage == 1 && math.Abs(pos-a.smokeSeek) < 2 {
			a.smokeStage = 2
		}
		if a.smokeStage == 2 && pos >= a.smokeSeek+1 && a.smokeNext {
			a.smokeFirstEpisode = a.playingEpisode.ID
			a.smokeStage = 3
			p.Seek(time.Duration(math.Max(0, p.Duration().Seconds()-1) * float64(time.Second)))
			fmt.Println("SMOKE seek verified; waiting for automatic next episode")
		}
		if (a.smokeStage == 2 && pos >= a.smokeSeek+1 && !a.smokeNext) || (a.smokeStage == 3 && a.playingEpisode.ID != a.smokeFirstEpisode && pos > 1) {
			if a.smokeNext && math.Abs(p.Rate()-2) > .01 {
				a.failSmoke(fmt.Sprintf("double speed lost across episode switch: %.2fx", p.Rate()))
				return
			}
			p.Pause()
			a.saveProgress()
			a.smokePassed = true
			if a.smokeNext {
				fmt.Printf("SMOKE automatic next verified: episode %d\n", a.playingEpisode.Number)
			}
			fmt.Printf("WebView media ready: duration=%.1fs seek=%.1fs position=%.1fs\n", p.Duration().Seconds(), a.smokeSeek, pos)
			mygo.App.Quit()
			return
		}
	}
	if a.switchingEpisode && !p.Ended() && p.Playing() {
		a.switchingEpisode = false
	}
	if !p.Ended() && p.Playing() {
		a.endedHandled = false
	}
	if p.Ended() && !a.endedHandled && !a.switchingEpisode {
		a.endedHandled = true
		a.saveProgress()
		if a.autoplay {
			a.jump(1)
		}
	}
}
func (a *app) failSmoke(reason string) { fmt.Println("SMOKE:", reason); mygo.App.Quit() }
func friendly(e error) string {
	if errors.Is(e, context.Canceled) {
		return "已取消"
	}
	if errors.Is(e, context.DeadlineExceeded) {
		return "请求超时，请检查网络后重试。"
	}
	switch {
	case errors.Is(e, pluginapi.ErrAnonymousLimited):
		return "当前来源限制了匿名访问，请稍后重试或切换来源。"
	case errors.Is(e, pluginapi.ErrRateLimited):
		return "请求过于频繁，请稍后重试。"
	case errors.Is(e, pluginapi.ErrAuthRequired):
		return "这部内容需要登录，请在该来源的账号页登录。"
	case errors.Is(e, pluginapi.ErrContentUnavailable):
		return "内容已下架或当前不可访问。"
	case errors.Is(e, pluginapi.ErrTransport):
		return "无法连接数据源，请检查网络后重试。"
	case errors.Is(e, plugins.ErrWorkerExited):
		return "当前数据源插件意外退出，请重试或重新启用插件。"
	case errors.Is(e, pluginapi.ErrUnsupported):
		return "当前插件未提供此功能。"
	}

	if strings.Contains(strings.ToLower(e.Error()), "ffmpeg") {
		return "视频准备失败，请确认已安装 FFmpeg，并检查视频编码和网络连接。"
	}
	return "操作未完成，请稍后重试或换一部短剧。"
}

// highestQuality 返回可选档位里分辨率最高的一档，用作未手动选择时的默认值。
// fallback 是片源实际选中的档位，优先采用。
func highestQuality(choices []string, fallback string) string {
	fb := strings.TrimSpace(fallback)
	if fb != "" && contains(choices, fb) {
		return fb
	}
	best, bestRank := "", -1
	for _, c := range choices {
		if c == "" || c == "自动" {
			continue
		}
		if rank := qualityRank(c); rank > bestRank {
			best, bestRank = c, rank
		}
	}
	if best == "" {
		return "自动"
	}
	return best
}

// qualityRank 从 "1080P 高清" 这类标签里取出分辨率数字用于比较。
func qualityRank(label string) int {
	rank, digits := 0, 0
	for _, r := range label {
		if r < '0' || r > '9' {
			if digits > 0 {
				break
			}
			continue
		}
		rank = rank*10 + int(r-'0')
		digits++
		if digits > 4 {
			break
		}
	}
	if digits == 0 {
		return 0
	}
	return rank
}
