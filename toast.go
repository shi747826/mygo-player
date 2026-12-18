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

const defaultToastDuration = 2600 * time.Millisecond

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

func tempCacheTargets(dataDir string) (cacheDir string, coverGlobs []string, pluginTmpFiles []string) {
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
	coverGlobs, _ = filepath.Glob(filepath.Join(os.TempDir(), "hgcover-*"))
	return cacheDir, coverGlobs, pluginTmpFiles
}

// tempCacheSummary reports the number of files and total bytes in temporary
// cache locations without touching library.json, preferences.json, or plugin-data/.
func tempCacheSummary(dataDir string) (fileCount int, totalBytes int64) {
	cacheDir, coverGlobs, pluginTmpFiles := tempCacheTargets(dataDir)
	if cacheDir != "" {
		c, b := inspectPathSize(cacheDir)
		fileCount += c
		totalBytes += b
	}
	for _, p := range coverGlobs {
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
	cacheDir, coverGlobs, pluginTmpFiles := tempCacheTargets(dataDir)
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

	for _, target := range coverGlobs {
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
