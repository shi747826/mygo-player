package main

import (
	"cmp"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"mygo-player/internal/plugins"
)

var coverHTTPClient = func() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = plugins.ProxyFunc
	return &http.Client{Transport: tr}
}()

const (
	coverFailureCooldown       = 30 * time.Second
	coverCacheMaxBytes   int64 = 160 << 20
	coverDecodeMaxSide         = 640
)

// cover keeps a bounded in-memory cache. Metadata and playback never wait for art.
func (a *app) cover(raw string) *ui.Bitmap {
	if raw == "" || a.closed {
		return nil
	}
	if b, ok := a.covers[raw]; ok {
		a.touchCover(raw)
		return b
	}
	if until, ok := a.coverFailed[raw]; ok {
		if time.Now().Before(until) {
			return nil
		}
		delete(a.coverFailed, raw)
	}
	if a.coverPending[raw] || len(a.coverPending) >= 160 || a.win == nil {
		return nil
	}
	u, e := url.Parse(raw)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	a.coverPending[raw] = true
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		select {
		case a.coverSlots <- struct{}{}:
			defer func() { <-a.coverSlots }()
		case <-ctx.Done():
			a.win.Update(func() { delete(a.coverPending, raw) })
			return
		}
		var data []byte
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if e == nil {
			resp, e := coverHTTPClient.Do(req)
			if e == nil {
				if resp.StatusCode == 200 {
					data, _ = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
				}
				resp.Body.Close()
			}
		}
		if dec, err := decodeCoverBytes(data); err == nil {
			data = dec
		}
		var b *ui.Bitmap
		var approxBytes int64
		if len(data) > 0 {
			if decoded, err := ui.DecodeBitmapScaled(data, coverDecodeMaxSide); err == nil && decoded != nil {
				b = decoded
			} else if decoded, err := ui.DecodeBitmap(data); err == nil {
				b = decoded
			}
			if b != nil {
				w, h := b.Size()
				if w > 0 && h > 0 {
					approxBytes = int64(w) * int64(h) * 4
				} else {
					approxBytes = int64(len(data)) * 4
				}
			}
		}
		a.win.Update(func() {
			if a.closed {
				return
			}
			delete(a.coverPending, raw)
			if b == nil {
				if a.coverFailed == nil {
					a.coverFailed = map[string]time.Time{}
				}
				a.coverFailed[raw] = time.Now().Add(coverFailureCooldown)
				return
			}
			delete(a.coverFailed, raw)
			if a.coverBytes == nil {
				a.coverBytes = map[string]int64{}
			}
			if prev, ok := a.coverBytes[raw]; ok {
				a.coverTotalBytes -= prev
			}
			a.covers[raw] = b
			a.coverBytes[raw] = approxBytes
			a.coverTotalBytes += approxBytes
			a.touchCover(raw)
			a.trimCovers()
		})
	}()
	return nil
}

// decodeCoverBytes converts covers the Go image decoders cannot read
// (notably HEIC, which the CDN serves) into a portable format it can.
// macOS uses the system sips tool; everywhere else the bundled FFmpeg
// decodes the image, since WebView2 cannot render HEIC on its own.
func decodeCoverBytes(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	// Most responses are JPEG/PNG/WebP/GIF; quick-sniff before shelling out.
	kind := http.DetectContentType(data)
	switch kind {
	case "image/jpeg", "image/png", "image/webp", "image/gif":
		return data, nil
	}
	// HEIC/HEIF are ISO-BMFF: bytes 4..8 spell "ftyp".
	heic := len(data) >= 12 && string(data[4:8]) == "ftyp"
	if !heic && kind != "image/heic" && kind != "image/heif" {
		return data, nil
	}
	if runtime.GOOS == "darwin" {
		if converted, err := convertCoverWithSips(data); err == nil {
			return converted, nil
		}
	}
	return convertCoverWithFFmpeg(data)
}

func convertCoverWithSips(data []byte) ([]byte, error) {
	sips, err := exec.LookPath("sips")
	if err != nil {
		return nil, errUnsupportedImage
	}
	dir, err := os.MkdirTemp("", "hgcover-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "cover.heic")
	out := filepath.Join(dir, "cover.png")
	if err := os.WriteFile(in, data, 0600); err != nil {
		return nil, err
	}
	// No user input reaches sips; the fixed -s format png plus temp paths only.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sips, "-s", "format", "png", in, "--out", out)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}

// convertCoverWithFFmpeg decodes HEIC covers with the FFmpeg build the host
// ships next to the app. Without it Windows shows blank artwork, as WebView2
// has no HEIF decoder of its own.
func convertCoverWithFFmpeg(data []byte) ([]byte, error) {
	ffmpeg := os.Getenv("MYGO_PLAYER_FFMPEG")
	if ffmpeg == "" {
		name := "ffmpeg"
		if runtime.GOOS == "windows" {
			name = "ffmpeg.exe"
		}
		if path, err := exec.LookPath(name); err == nil {
			ffmpeg = path
		}
	}
	if ffmpeg == "" {
		return nil, errUnsupportedImage
	}
	dir, err := os.MkdirTemp("", "hgcover-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "cover.heic")
	out := filepath.Join(dir, "cover.png")
	if err := os.WriteFile(in, data, 0600); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-v", "error", "-nostdin", "-y", "-i", in, "-frames:v", "1", out)
	configureCoverCommand(cmd)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return os.ReadFile(out)
}

var errUnsupportedImage = &coverError{"unsupported image format"}

type coverError struct{ msg string }

func (e *coverError) Error() string { return e.msg }

// coverCacheLimit 是内存里保留的封面张数上限。
const coverCacheLimit = 600

// trimCovers 超过上限时按最近使用时间淘汰最旧的四分之一。
//
// 以前是整表清空，会让大量卡片同时退回占位图再重新加载，看起来像整页刷新；
// 现在只腾出需要的空间，并且正在看的卡片因为刚被访问过不会被选中。
func (a *app) trimCovers() {
	if len(a.covers) < coverCacheLimit && a.coverTotalBytes <= coverCacheMaxBytes {
		return
	}
	targetCount := coverCacheLimit - coverCacheLimit/4
	targetBytes := coverCacheMaxBytes - coverCacheMaxBytes/4
	type entry struct {
		raw  string
		used int64
	}
	entries := make([]entry, 0, len(a.covers))
	for raw := range a.covers {
		entries = append(entries, entry{raw, a.coverUsed[raw]})
	}
	slices.SortFunc(entries, func(x, y entry) int {
		return cmp.Compare(x.used, y.used)
	})
	for _, e := range entries {
		if len(a.covers) <= targetCount && a.coverTotalBytes <= targetBytes {
			break
		}
		delete(a.covers, e.raw)
		delete(a.coverUsed, e.raw)
		if b, ok := a.coverBytes[e.raw]; ok {
			a.coverTotalBytes -= b
			delete(a.coverBytes, e.raw)
		}
	}
	if a.coverTotalBytes < 0 {
		a.coverTotalBytes = 0
	}
}

// touchCover 记下这张封面最近一次被使用的时间，供淘汰时区分新旧。
func (a *app) touchCover(raw string) {
	a.coverSeq++
	a.coverUsed[raw] = a.coverSeq
}
