//go:build windows

package plugins

import (
	"context"
	"net/url"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const windowsProxyCacheTTL = 5 * time.Second

type winProxyCacheEntry struct {
	at    time.Time
	proxy *url.URL
}

var (
	winProxyCacheMu sync.Mutex
	winProxyCache   = map[string]winProxyCacheEntry{}

	winRegCacheMu sync.Mutex
	winRegCache   struct {
		at      time.Time
		enabled bool
		server  string
		bypass  string
	}
)

type winHTTPAPI struct {
	ieConfig, open, setTimeouts, proxyForURL, globalFree *syscall.LazyProc
	session                                              uintptr
}

var (
	winHTTPOnce sync.Once
	winHTTPInst *winHTTPAPI
)

func getWinHTTP() *winHTTPAPI {
	winHTTPOnce.Do(func() {
		kernel32 := syscall.NewLazyDLL("kernel32.dll")
		buf := make([]uint16, syscall.MAX_PATH)
		n, _, _ := kernel32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if n == 0 || int(n) > len(buf) {
			return
		}
		dll := syscall.NewLazyDLL(syscall.UTF16ToString(buf[:n]) + `\winhttp.dll`)
		w := &winHTTPAPI{
			ieConfig:    dll.NewProc("WinHttpGetIEProxyConfigForCurrentUser"),
			open:        dll.NewProc("WinHttpOpen"),
			setTimeouts: dll.NewProc("WinHttpSetTimeouts"),
			proxyForURL: dll.NewProc("WinHttpGetProxyForUrl"),
			globalFree:  kernel32.NewProc("GlobalFree"),
		}
		for _, p := range []*syscall.LazyProc{w.ieConfig, w.open, w.setTimeouts, w.proxyForURL, w.globalFree} {
			if p.Find() != nil {
				return
			}
		}
		agent, _ := syscall.UTF16PtrFromString("mygo-player")
		const winhttpAccessTypeNoProxy = 1
		w.session, _, _ = w.open.Call(uintptr(unsafe.Pointer(agent)), winhttpAccessTypeNoProxy, 0, 0, 0)
		if w.session != 0 {
			w.setTimeouts.Call(w.session, 3000, 3000, 3000, 3000)
		}
		winHTTPInst = w
	})
	return winHTTPInst
}

const (
	winhttpAccessTypeNamedProxy = 3
	winhttpAutoproxyAutoDetect  = 0x1
	winhttpAutoproxyConfigURL   = 0x2
	winhttpAutoDetectTypeDHCP   = 0x1
	winhttpAutoDetectTypeDNSA   = 0x2
)

type winIEProxyConfig struct {
	autoDetect    int32
	autoConfigURL *uint16
	proxy         *uint16
	proxyBypass   *uint16
}

type winAutoProxyOptions struct {
	flags                 uint32
	autoDetectFlags       uint32
	autoConfigURL         *uint16
	reserved1             uintptr
	reserved2             uint32
	autoLogonIfChallenged int32
}

type winProxyInfo struct {
	accessType  uint32
	proxy       *uint16
	proxyBypass *uint16
}

func (w *winHTTPAPI) takeString(p *uint16) string {
	if p == nil {
		return ""
	}
	n := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(p), 2*n)) != 0 {
		n++
	}
	s := syscall.UTF16ToString(unsafe.Slice(p, n))
	w.globalFree.Call(uintptr(unsafe.Pointer(p)))
	return s
}

func (w *winHTTPAPI) autoProxy(target *url.URL, detect bool, pac string) (*url.URL, bool) {
	if w.session == 0 || target == nil {
		return nil, false
	}
	opts := winAutoProxyOptions{autoLogonIfChallenged: 1}
	if detect {
		opts.flags |= winhttpAutoproxyAutoDetect
		opts.autoDetectFlags = winhttpAutoDetectTypeDHCP | winhttpAutoDetectTypeDNSA
	}
	if pac != "" {
		u, err := syscall.UTF16PtrFromString(pac)
		if err != nil {
			return nil, false
		}
		opts.flags |= winhttpAutoproxyConfigURL
		opts.autoConfigURL = u
	}
	u, err := syscall.UTF16PtrFromString(target.String())
	if err != nil {
		return nil, false
	}
	var info winProxyInfo
	if ok, _, _ := w.proxyForURL.Call(w.session, uintptr(unsafe.Pointer(u)), uintptr(unsafe.Pointer(&opts)), uintptr(unsafe.Pointer(&info))); ok == 0 {
		return nil, false
	}
	proxy, bypass := w.takeString(info.proxy), w.takeString(info.proxyBypass)
	if info.accessType != winhttpAccessTypeNamedProxy {
		return nil, true
	}
	if windowsBypassMatches(bypass, target.Hostname()) {
		return nil, true
	}
	return parseWindowsProxyServer(target.Scheme, proxy), true
}

func cloneProxyURL(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

// windowsSystemProxy returns the proxy that Windows applications use for
// HTTPS, or nil when the system proxy is off.
func windowsSystemProxy(ctx context.Context) *url.URL {
	target, _ := url.Parse("https://api.github.com/")
	return windowsSystemProxyForURL(ctx, target)
}

// windowsSystemProxyForURL resolves the Windows system proxy for target using
// WinHTTP (WPAD, PAC AutoConfigURL, and manual proxy with bypass list), with a
// short TTL cache and fallback to `reg query` when WinHTTP is unavailable.
func windowsSystemProxyForURL(ctx context.Context, target *url.URL) *url.URL {
	if target == nil || (target.Scheme != "http" && target.Scheme != "https") {
		return nil
	}
	cacheKey := target.Scheme + "://" + target.Host
	winProxyCacheMu.Lock()
	if entry, ok := winProxyCache[cacheKey]; ok && time.Since(entry.at) < windowsProxyCacheTTL {
		winProxyCacheMu.Unlock()
		return cloneProxyURL(entry.proxy)
	}
	winProxyCacheMu.Unlock()

	resolved := resolveWindowsSystemProxy(ctx, target)
	if ctx.Err() != nil {
		return nil
	}

	winProxyCacheMu.Lock()
	if len(winProxyCache) > 64 {
		winProxyCache = map[string]winProxyCacheEntry{}
	}
	winProxyCache[cacheKey] = winProxyCacheEntry{at: time.Now(), proxy: cloneProxyURL(resolved)}
	winProxyCacheMu.Unlock()
	return resolved
}

func resolveWindowsSystemProxy(ctx context.Context, target *url.URL) *url.URL {
	if w := getWinHTTP(); w != nil {
		var cfg winIEProxyConfig
		if ok, _, _ := w.ieConfig.Call(uintptr(unsafe.Pointer(&cfg))); ok != 0 {
			pac := w.takeString(cfg.autoConfigURL)
			proxy := w.takeString(cfg.proxy)
			bypass := w.takeString(cfg.proxyBypass)
			if cfg.autoDetect != 0 || pac != "" {
				if p, ok := w.autoProxy(target, cfg.autoDetect != 0, pac); ok {
					return p
				}
			}
			if proxy != "" && !windowsBypassMatches(bypass, target.Hostname()) {
				return parseWindowsProxyServer(target.Scheme, proxy)
			}
			return nil
		}
	}
	return resolveWindowsRegistryProxy(ctx, target)
}

func resolveWindowsRegistryProxy(ctx context.Context, target *url.URL) *url.URL {
	winRegCacheMu.Lock()
	if !winRegCache.at.IsZero() && time.Since(winRegCache.at) < windowsProxyCacheTTL {
		enabled, server, bypass := winRegCache.enabled, winRegCache.server, winRegCache.bypass
		winRegCacheMu.Unlock()
		if !enabled || windowsBypassMatches(bypass, target.Hostname()) {
			return nil
		}
		return parseWindowsProxyServer(target.Scheme, server)
	}
	winRegCacheMu.Unlock()

	raw, err := githubCommand(ctx, githubCommandTimeout, "reg", "query",
		`HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`)
	if ctx.Err() != nil {
		return nil
	}
	var enabled bool
	var server, bypass string
	if err == nil {
		enabled, server, bypass, _ = parseWindowsRegQuery(string(raw))
	}
	winRegCacheMu.Lock()
	winRegCache.at = time.Now()
	winRegCache.enabled = enabled
	winRegCache.server = server
	winRegCache.bypass = bypass
	winRegCacheMu.Unlock()

	if !enabled || windowsBypassMatches(bypass, target.Hostname()) {
		return nil
	}
	return parseWindowsProxyServer(target.Scheme, server)
}
