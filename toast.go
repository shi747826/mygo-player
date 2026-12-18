package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	defaultToastDuration          = 2600 * time.Millisecond
	stalePluginPlaybackTempMaxAge = 6 * time.Hour
)

type toastState struct {
	message   string
	isError   bool
	expiresAt time.Time
	seq       uint64
	timer     *time.Timer
}

var (
	toastMu     sync.Mutex
	toastStates = map[*app]*toastState{}
)

func (a *app) showToast(msg string) {
	a.showToastWithDuration(msg, false, defaultToastDuration)
}

func (a *app) showErrorToast(msg string) {
	a.showToastWithDuration(msg, true, defaultToastDuration)
}

func (a *app) showToastWithDuration(msg string, isError bool, d time.Duration) {
	msg = strings.TrimSpace(msg)
	if a == nil || msg == "" {
		return
	}
	if d <= 0 {
		d = defaultToastDuration
	}
	now := time.Now()
	win := a.win

	toastMu.Lock()
	st := toastStates[a]
	if st == nil {
		st = &toastState{}
		toastStates[a] = st
	}
	if st.timer != nil {
		st.timer.Stop()
	}
	st.seq++
	seq := st.seq
	st.message = msg
	st.isError = isError
	st.expiresAt = now.Add(d)
	st.timer = time.AfterFunc(d, func() {
		toastMu.Lock()
		cur := toastStates[a]
		expired := cur != nil && cur.seq == seq
		if expired {
			delete(toastStates, a)
		}
		toastMu.Unlock()
		if expired && win != nil && !a.closed {
			win.Invalidate()
		}
	})
	toastMu.Unlock()

	if win != nil && !a.closed {
		win.Invalidate()
	}
}

func (a *app) activeToast() (msg string, isError bool, ok bool) {
	if a == nil {
		return "", false, false
	}
	now := time.Now()
	toastMu.Lock()
	defer toastMu.Unlock()
	st := toastStates[a]
	if st == nil || st.message == "" || !now.Before(st.expiresAt) {
		if st != nil && !now.Before(st.expiresAt) {
			if st.timer != nil {
				st.timer.Stop()
			}
			delete(toastStates, a)
		}
		return "", false, false
	}
	return st.message, st.isError, true
}

func (a *app) toastOverlay(c *ui.Context) {
	msg, isError, ok := a.activeToast()
	if !ok {
		return
	}
	bg := appleSurface
	border := appleHairline
	fg := appleInk
	if isError {
		bg = ui.RGBA(212, 47, 69, .94)
		border = ui.RGBA(255, 255, 255, .24)
		fg = ui.Hex("#ffffff")
	}
	ui.Box(c.Key("toast-overlay")).Absolute().Left(0).Right(0).Bottom(28).ZIndex(60).
		IgnoreInput(true).Center().Children(func() {
		pill := ui.Row(c.Key("toast-pill")).Padding(10, 18).Radius(999).
			Background(bg).Border(1, border).
			Shadow(0, 10, 28, -8, ui.RGBA(0, 0, 0, .28)).
			AlignItems(ui.Center).MaxWidth(480)
		if !isError {
			glassPane(pill, .92)
		}
		pill.Children(func() {
			ui.Text(c, msg).FontSize(13).FontWeight(500).TextColor(fg).Wrap()
		})
	})
}

// debugLogDir returns the platform-standard directory for player debug logs.
func debugLogDir() string {
	return debugLogDirFor("")
}

func debugLogDirFor(dataDir string) string {
	if runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, "Library", "Logs", "mygo-player-debug")
		}
	}
	if strings.TrimSpace(dataDir) == "" {
		if base, err := os.UserConfigDir(); err == nil && base != "" {
			dataDir = filepath.Join(base, "mygo-player")
		}
	}
	if strings.TrimSpace(dataDir) == "" {
		return filepath.Join(os.TempDir(), "mygo-player-logs")
	}
	return filepath.Join(dataDir, "logs")
}

// openDirectoryInShell ensures dir exists and opens it in the OS file manager.
func openDirectoryInShell(dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return errors.New("empty directory path")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return mygo.Shell.OpenPath(dir)
}

func inspectPathSize(path string) (fileCount int, totalBytes int64) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, 0
	}
	if !info.IsDir() {
		return 1, info.Size()
	}
	_ = filepath.WalkDir(path, func(_ string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			fileCount++
			totalBytes += fi.Size()
		}
		return nil
	})
	return fileCount, totalBytes
}

// isPluginPlaybackTempDirName reports whether name follows the plugin playback
// temporary directory convention (<plugin-id>-playback-<suffix>).
func isPluginPlaybackTempDirName(name string) bool {
	prefix, suffix, ok := strings.Cut(name, "-playback-")
	if !ok || prefix == "" || suffix == "" {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if i == 0 {
			if !isLower && !isDigit {
				return false
			}
			continue
		}
		if !isLower && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func dirLatestModTime(dir string, fallback time.Time) time.Time {
	latest := fallback
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if info, err := d.Info(); err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
		return nil
	})
	return latest
}

// stalePluginPlaybackTempDirs returns leftover plugin playback temp directories
// under tempDir whose latest modification time is at least maxAge old, avoiding
// active playback or prefetch sessions.
func stalePluginPlaybackTempDirs(tempDir string, now time.Time, maxAge time.Duration) []string {
	tempDir = strings.TrimSpace(tempDir)
	if tempDir == "" || maxAge < 0 {
		return nil
	}
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		return nil
	}
	var stale []string
	for _, entry := range entries {
		if !entry.IsDir() || !isPluginPlaybackTempDirName(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		full := filepath.Join(tempDir, entry.Name())
		latest := dirLatestModTime(full, info.ModTime())
		if now.Sub(latest) >= maxAge {
			stale = append(stale, full)
		}
	}
	return stale
}

func cleanupStalePluginPlaybackTempDirs(tempDir string, now time.Time, maxAge time.Duration) (removed int, freedBytes int64, err error) {
	var firstErr error
	for _, target := range stalePluginPlaybackTempDirs(tempDir, now, maxAge) {
		c, b := inspectPathSize(target)
		if rmErr := os.RemoveAll(target); rmErr != nil {
			if !errors.Is(rmErr, os.ErrNotExist) && firstErr == nil {
				firstErr = rmErr
			}
			continue
		}
		removed += c
		freedBytes += b
	}
	return removed, freedBytes, firstErr
}

func tempCacheTargets(dataDir string) (cacheDir string, tempDirs []string, pluginTmpFiles []string) {
	return tempCacheTargetsFor(dataDir, os.TempDir(), time.Now())
}

func tempCacheTargetsFor(dataDir, tempDir string, now time.Time) (cacheDir string, tempDirs []string, pluginTmpFiles []string) {
	if strings.TrimSpace(dataDir) != "" {
		cacheDir = filepath.Join(dataDir, "cache")
		pluginsDir := filepath.Join(dataDir, "plugins")
		if info, err := os.Stat(pluginsDir); err == nil && info.IsDir() {
			_ = filepath.WalkDir(pluginsDir, func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if strings.HasSuffix(strings.ToLower(d.Name()), ".tmp") {
					pluginTmpFiles = append(pluginTmpFiles, path)
				}
				return nil
			})
		}
	}
	if strings.TrimSpace(tempDir) != "" {
		coverGlobs, _ := filepath.Glob(filepath.Join(tempDir, "hgcover-*"))
		tempDirs = append(tempDirs, coverGlobs...)
		tempDirs = append(tempDirs, stalePluginPlaybackTempDirs(tempDir, now, stalePluginPlaybackTempMaxAge)...)
	}
	return cacheDir, tempDirs, pluginTmpFiles
}

// tempCacheSummary reports the number of files and total bytes in temporary
// cache locations without touching library.json, preferences.json, or plugin-data/.
func tempCacheSummary(dataDir string) (fileCount int, totalBytes int64) {
	return tempCacheSummaryFor(dataDir, os.TempDir(), time.Now())
}

func tempCacheSummaryFor(dataDir, tempDir string, now time.Time) (fileCount int, totalBytes int64) {
	cacheDir, tempDirs, pluginTmpFiles := tempCacheTargetsFor(dataDir, tempDir, now)
	if cacheDir != "" {
		c, b := inspectPathSize(cacheDir)
		fileCount += c
		totalBytes += b
	}
	for _, p := range tempDirs {
		c, b := inspectPathSize(p)
		fileCount += c
		totalBytes += b
	}
	for _, p := range pluginTmpFiles {
		c, b := inspectPathSize(p)
		fileCount += c
		totalBytes += b
	}
	return fileCount, totalBytes
}

// clearTempCache removes temporary cache files and partial plugin downloads
// without touching library.json, preferences.json, libraries/, or plugin-data/.
func clearTempCache(dataDir string) (removed int, freedBytes int64, err error) {
	return clearTempCacheFor(dataDir, os.TempDir(), time.Now())
}

func clearTempCacheFor(dataDir, tempDir string, now time.Time) (removed int, freedBytes int64, err error) {
	cacheDir, tempDirs, pluginTmpFiles := tempCacheTargetsFor(dataDir, tempDir, now)
	var firstErr error
	recordErr := func(e error) {
		if e != nil && !errors.Is(e, os.ErrNotExist) && firstErr == nil {
			firstErr = e
		}
	}

	if cacheDir != "" {
		if entries, readErr := os.ReadDir(cacheDir); readErr == nil {
			for _, entry := range entries {
				target := filepath.Join(cacheDir, entry.Name())
				c, b := inspectPathSize(target)
				if rmErr := os.RemoveAll(target); rmErr != nil {
					recordErr(rmErr)
					continue
				}
				removed += c
				freedBytes += b
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			recordErr(readErr)
		}
	}

	for _, target := range tempDirs {
		c, b := inspectPathSize(target)
		if rmErr := os.RemoveAll(target); rmErr != nil {
			recordErr(rmErr)
			continue
		}
		removed += c
		freedBytes += b
	}

	for _, target := range pluginTmpFiles {
		c, b := inspectPathSize(target)
		if rmErr := os.Remove(target); rmErr != nil {
			recordErr(rmErr)
			continue
		}
		removed += c
		freedBytes += b
	}

	return removed, freedBytes, firstErr
}
