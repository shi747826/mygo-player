package plugins

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultRangeMinSize = 512 << 10 // 512 KiB
	defaultRangeWorkers = 6
	minChunkSize        = 256 << 10 // 256 KiB
	maxChunkSize        = 4 << 20   // 4 MiB
	defaultStallTimeout = 30 * time.Second
	defaultChunkRetries = 3
	progressMinInterval = 200 * time.Millisecond
	resumeMaxAge        = 24 * time.Hour
)

// ErrDownloadStalled is returned when no response body bytes arrive within the
// stall/idle timeout window. It wraps context.DeadlineExceeded so existing
// timeout checks continue to recognize it.
var ErrDownloadStalled = fmt.Errorf("download stalled without data: %w", context.DeadlineExceeded)

var errRangeUnsupported = errors.New("server does not support byte ranges")

// DownloadProgress describes the current stage and byte-level download progress
// for a plugin install or update.
type DownloadProgress struct {
	Stage            string
	DownloadedBytes  int64
	TotalBytes       int64
	SpeedBytesPerSec float64
}

type downloadOptions struct {
	cacheDir     string
	cacheKey     string
	expectedSize int64
	maxBytes     int64
	workers      int
	minRangeSize int64
	stallTimeout time.Duration
	chunkRetries int
	onProgress   func(DownloadProgress)
}

func (o downloadOptions) withDefaults() downloadOptions {
	if o.cacheDir == "" {
		o.cacheDir = filepath.Join(os.TempDir(), "mygo-player-downloads")
	}
	if o.workers <= 0 {
		o.workers = defaultRangeWorkers
	}
	if o.minRangeSize <= 0 {
		o.minRangeSize = defaultRangeMinSize
	}
	if o.stallTimeout <= 0 {
		o.stallTimeout = defaultStallTimeout
	}
	if o.chunkRetries <= 0 {
		o.chunkRetries = defaultChunkRetries
	}
	return o
}

// stallReader wraps an io.ReadCloser and aborts any Read that receives no bytes
// for timeout duration by closing the underlying reader.
type stallReader struct {
	rc      io.ReadCloser
	timeout time.Duration
	stalled atomic.Bool
	closed  atomic.Bool
}

func newStallReader(rc io.ReadCloser, timeout time.Duration) *stallReader {
	if timeout <= 0 {
		timeout = defaultStallTimeout
	}
	return &stallReader{rc: rc, timeout: timeout}
}

func (s *stallReader) Read(p []byte) (int, error) {
	if s.stalled.Load() {
		return 0, ErrDownloadStalled
	}
	timer := time.AfterFunc(s.timeout, func() {
		if !s.closed.Load() {
			s.stalled.Store(true)
			_ = s.rc.Close()
		}
	})
	n, err := s.rc.Read(p)
	timer.Stop()
	if err != nil && s.stalled.Load() {
		return n, ErrDownloadStalled
	}
	return n, err
}

func (s *stallReader) Close() error {
	s.closed.Store(true)
	return s.rc.Close()
}

type progressTracker struct {
	mu           sync.Mutex
	total        int64
	downloaded   int64
	lastEmitAt   time.Time
	lastEmitPct  int64
	lastSampleAt time.Time
	lastSampleB  int64
	smoothSpeed  float64
	fn           func(DownloadProgress)
}

func newProgressTracker(total int64, fn func(DownloadProgress)) *progressTracker {
	now := time.Now()
	return &progressTracker{
		total:        total,
		lastEmitPct:  -1,
		lastSampleAt: now,
		fn:           fn,
	}
}

func (p *progressTracker) setTotal(total int64) {
	if p == nil || total <= 0 {
		return
	}
	p.mu.Lock()
	p.total = total
	p.mu.Unlock()
}

func (p *progressTracker) add(delta int64, force bool) {
	if p == nil || p.fn == nil {
		return
	}
	now := time.Now()
	p.mu.Lock()
	p.downloaded += delta
	if p.downloaded < 0 {
		p.downloaded = 0
	}
	dl, total := p.downloaded, p.total
	dt := now.Sub(p.lastSampleAt).Seconds()
	if dt >= 0.25 {
		inst := float64(dl-p.lastSampleB) / dt
		if inst < 0 {
			inst = 0
		}
		if p.smoothSpeed == 0 {
			p.smoothSpeed = inst
		} else {
			p.smoothSpeed = 0.35*inst + 0.65*p.smoothSpeed
		}
		p.lastSampleAt = now
		p.lastSampleB = dl
	}
	var pct int64 = -1
	if total > 0 {
		pct = min(100, 100*dl/total)
	}
	shouldEmit := force ||
		p.lastEmitAt.IsZero() ||
		(pct >= 0 && pct > p.lastEmitPct) ||
		now.Sub(p.lastEmitAt) >= progressMinInterval ||
		(total > 0 && dl >= total)
	if !shouldEmit {
		p.mu.Unlock()
		return
	}
	p.lastEmitAt = now
	if pct >= 0 {
		p.lastEmitPct = pct
	}
	speed := p.smoothSpeed
	p.mu.Unlock()
	p.fn(DownloadProgress{
		Stage:            "github:download",
		DownloadedBytes:  dl,
		TotalBytes:       total,
		SpeedBytesPerSec: speed,
	})
}

func (p *progressTracker) reset(initial int64) {
	if p == nil {
		return
	}
	now := time.Now()
	p.mu.Lock()
	p.downloaded = initial
	p.lastSampleB = initial
	p.lastSampleAt = now
	p.smoothSpeed = 0
	p.lastEmitPct = -1
	p.mu.Unlock()
}

type resumeState struct {
	TotalSize int64  `json:"totalSize"`
	ChunkSize int64  `json:"chunkSize"`
	ETag      string `json:"etag,omitempty"`
	Completed []bool `json:"completed"`
}

func resumePaths(opts downloadOptions) (partPath, statePath string) {
	sum := sha256.Sum256([]byte(opts.cacheKey))
	base := filepath.Join(opts.cacheDir, hex.EncodeToString(sum[:16]))
	return base + ".part", base + ".state.json"
}

func cleanStaleResumeFiles(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-resumeMaxAge)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".part") && !strings.HasSuffix(name, ".state.json") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

func removeResumeFiles(opts downloadOptions) {
	if opts.cacheKey == "" {
		return
	}
	partPath, statePath := resumePaths(opts)
	_ = os.Remove(partPath)
	_ = os.Remove(statePath)
}

func chooseChunkSize(total int64, workers int) int64 {
	if workers < 1 {
		workers = defaultRangeWorkers
	}
	// Aim for ~2-3 chunks per worker so fast workers can pick up work from slow
	// ones and interrupted downloads resume with good granularity.
	size := total / int64(workers*3)
	if size < minChunkSize {
		size = minChunkSize
	}
	if size > maxChunkSize {
		size = maxChunkSize
	}
	return size
}

func loadOrInitResume(partPath, statePath string, total, chunkSize int64, etag string) (*os.File, *resumeState, error) {
	if err := os.MkdirAll(filepath.Dir(partPath), 0o700); err != nil {
		return nil, nil, err
	}
	numChunks := int((total + chunkSize - 1) / chunkSize)
	var state resumeState
	if raw, err := os.ReadFile(statePath); err == nil {
		if json.Unmarshal(raw, &state) == nil &&
			state.TotalSize == total &&
			state.ChunkSize == chunkSize &&
			len(state.Completed) == numChunks &&
			(etag == "" || state.ETag == "" || state.ETag == etag) {
			if info, err := os.Stat(partPath); err == nil && info.Size() == total {
				f, err := os.OpenFile(partPath, os.O_RDWR, 0o600)
				if err == nil {
					if state.ETag == "" {
						state.ETag = etag
					}
					return f, &state, nil
				}
			}
		}
	}
	_ = os.Remove(partPath)
	_ = os.Remove(statePath)
	f, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if err := f.Truncate(total); err != nil {
		_ = f.Close()
		_ = os.Remove(partPath)
		return nil, nil, err
	}
	state = resumeState{
		TotalSize: total,
		ChunkSize: chunkSize,
		ETag:      etag,
		Completed: make([]bool, numChunks),
	}
	_ = saveResumeState(statePath, &state)
	return f, &state, nil
}

func saveResumeState(statePath string, state *resumeState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp := statePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, statePath)
}

type resolvedAsset struct {
	directURL    string
	sendToken    bool
	totalSize    int64
	acceptRanges bool
	etag         string
	// directResp is non-nil when the API endpoint itself returned 200 OK
	// without redirecting (common in unit tests) and we should stream it
	// directly instead of issuing a second request.
	directResp *http.Response
}

func (g githubInstaller) noRedirectClient() http.Client {
	client := *g.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client
}

func (g githubInstaller) validateRedirectURL(rawLocation string, from *url.URL) (string, error) {
	loc, err := url.Parse(rawLocation)
	if err != nil {
		return "", errors.New("plugin: invalid GitHub download redirect")
	}
	resolved := from.ResolveReference(loc)
	base, _ := url.Parse(g.apiBase)
	if resolved.Scheme != "https" && !(base != nil && base.Scheme == "http" && resolved.Scheme == "http") {
		return "", errors.New("plugin: insecure GitHub download redirect")
	}
	return resolved.String(), nil
}

// resolveAssetTarget resolves a GitHub Asset API URL to its final downloadable
// target and probes Accept-Ranges / Content-Length.
func (g githubInstaller) resolveAssetTarget(ctx context.Context, endpoint, token string, expectedSize int64) (*resolvedAsset, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return nil, errors.New("plugin: invalid GitHub API endpoint")
	}
	base, _ := url.Parse(g.apiBase)
	if req.URL.Scheme != base.Scheme || req.URL.Host != base.Host || !strings.HasPrefix(req.URL.Path, "/repos/") {
		return nil, errors.New("plugin: untrusted GitHub API asset endpoint")
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("User-Agent", "mygo-player")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := g.noRedirectClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, g.wrapRequestError(ctx, err)
	}
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		loc := resp.Header.Get("Location")
		_ = resp.Body.Close()
		if loc == "" {
			return nil, errors.New("plugin: GitHub redirect missing Location")
		}
		directURL, err := g.validateRedirectURL(loc, req.URL)
		if err != nil {
			return nil, err
		}
		total, acceptRanges, etag := g.probeDirectURL(ctx, directURL, expectedSize)
		return &resolvedAsset{
			directURL:    directURL,
			sendToken:    false,
			totalSize:    total,
			acceptRanges: acceptRanges,
			etag:         etag,
		}, nil
	case http.StatusOK:
		acceptRanges := strings.EqualFold(strings.TrimSpace(resp.Header.Get("Accept-Ranges")), "bytes")
		total := resp.ContentLength
		if total <= 0 && expectedSize > 0 {
			total = expectedSize
		}
		etag := resp.Header.Get("ETag")
		return &resolvedAsset{
			directURL:    endpoint,
			sendToken:    true,
			totalSize:    total,
			acceptRanges: acceptRanges,
			etag:         etag,
			directResp:   resp,
		}, nil
	default:
		_ = resp.Body.Close()
		return nil, githubHTTPStatusError(resp.StatusCode)
	}
}

func (g githubInstaller) probeDirectURL(ctx context.Context, directURL string, fallbackSize int64) (total int64, acceptRanges bool, etag string) {
	total = fallbackSize
	req, err := http.NewRequestWithContext(ctx, "HEAD", directURL, nil)
	if err != nil {
		return total, false, ""
	}
	req.Header.Set("User-Agent", "mygo-player")
	client := g.directClient()
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			if resp.ContentLength > 0 {
				total = resp.ContentLength
			}
			acceptRanges = strings.EqualFold(strings.TrimSpace(resp.Header.Get("Accept-Ranges")), "bytes")
			etag = resp.Header.Get("ETag")
			if acceptRanges && total > 0 {
				return total, true, etag
			}
		}
	}
	// Some CDNs reject HEAD or omit Accept-Ranges on HEAD; probe with Range: bytes=0-0.
	rangeReq, err := http.NewRequestWithContext(ctx, "GET", directURL, nil)
	if err != nil {
		return total, false, etag
	}
	rangeReq.Header.Set("User-Agent", "mygo-player")
	rangeReq.Header.Set("Range", "bytes=0-0")
	rangeResp, err := client.Do(rangeReq)
	if err != nil {
		return total, false, etag
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(rangeResp.Body, 1024))
	_ = rangeResp.Body.Close()
	if rangeResp.StatusCode == http.StatusPartialContent {
		if parsed := parseContentRangeTotal(rangeResp.Header.Get("Content-Range")); parsed > 0 {
			total = parsed
		}
		if etag == "" {
			etag = rangeResp.Header.Get("ETag")
		}
		return total, total > 0, etag
	}
	return total, false, etag
}

func parseContentRangeTotal(header string) int64 {
	// Format: "bytes 0-0/12345"
	_, totalStr, ok := strings.Cut(strings.TrimSpace(header), "/")
	if !ok || totalStr == "*" {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(totalStr), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func (g githubInstaller) directClient() http.Client {
	base, _ := url.Parse(g.apiBase)
	client := *g.client
	previous := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		next.Header.Del("Authorization")
		if len(via) >= 10 {
			return errors.New("plugin: too many GitHub redirects")
		}
		if next.URL.Scheme != "https" && !(base != nil && base.Scheme == "http" && next.URL.Scheme == "http") {
			return errors.New("plugin: insecure GitHub download redirect")
		}
		if previous != nil {
			return previous(next, via)
		}
		return nil
	}
	return client
}

func (g githubInstaller) wrapRequestError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return fmt.Errorf("plugin: GitHub connection or response timed out: %w", context.DeadlineExceeded)
	}
	return errors.New("plugin: GitHub request failed")
}

func githubHTTPStatusError(code int) error {
	switch code {
	case 401, 403:
		return fmt.Errorf("plugin: GitHub HTTP %d: authentication or access denied; set GH_TOKEN/GITHUB_TOKEN or install GitHub CLI and run gh auth login", code)
	case 404:
		return errors.New("plugin: GitHub HTTP 404: repository or published release not found; private repositories require GH_TOKEN/GITHUB_TOKEN or GitHub CLI (gh auth login); a published platform ZIP is required, source builds are unsupported")
	default:
		return fmt.Errorf("plugin: GitHub HTTP %d", code)
	}
}

// downloadAssetToFile downloads a GitHub release asset to destPath using
// multi-threaded Range requests with resume and per-chunk retry when supported,
// falling back seamlessly to single-connection download with stall timeout.
func (g githubInstaller) downloadAssetToFile(ctx context.Context, endpoint, token, destPath string, opts downloadOptions) (int64, error) {
	opts = opts.withDefaults()
	cleanStaleResumeFiles(opts.cacheDir)

	resolved, err := g.resolveAssetTarget(ctx, endpoint, token, opts.expectedSize)
	if err != nil {
		return 0, err
	}
	if opts.maxBytes > 0 && resolved.totalSize > opts.maxBytes {
		if resolved.directResp != nil {
			_ = resolved.directResp.Body.Close()
		}
		return 0, errors.New("plugin: GitHub ZIP exceeds 256 MiB size limit")
	}

	tracker := newProgressTracker(resolved.totalSize, opts.onProgress)
	if resolved.acceptRanges && resolved.totalSize >= opts.minRangeSize {
		if resolved.directResp != nil {
			_ = resolved.directResp.Body.Close()
			resolved.directResp = nil
		}
		n, err := g.downloadRangedToFile(ctx, endpoint, token, resolved, destPath, opts, tracker)
		if err == nil {
			return n, nil
		}
		if !errors.Is(err, errRangeUnsupported) {
			return 0, err
		}
		// Proxy or CDN stripped Range header; fall back to single-connection download.
		tracker.reset(0)
	}

	return g.downloadSingleToFile(ctx, resolved, token, destPath, opts, tracker)
}

func (g githubInstaller) downloadSingleToFile(ctx context.Context, resolved *resolvedAsset, token, destPath string, opts downloadOptions, tracker *progressTracker) (int64, error) {
	var resp *http.Response
	if resolved.directResp != nil {
		resp = resolved.directResp
		resolved.directResp = nil
	} else {
		req, err := http.NewRequestWithContext(ctx, "GET", resolved.directURL, nil)
		if err != nil {
			return 0, errors.New("plugin: invalid GitHub download URL")
		}
		req.Header.Set("User-Agent", "mygo-player")
		if resolved.sendToken && token != "" {
			req.Header.Set("Accept", "application/octet-stream")
			req.Header.Set("Authorization", "Bearer "+token)
		}
		client := g.directClient()
		resp, err = client.Do(req)
		if err != nil {
			return 0, g.wrapRequestError(ctx, err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return 0, githubHTTPStatusError(resp.StatusCode)
		}
	}
	defer resp.Body.Close()
	if opts.maxBytes > 0 && resp.ContentLength > opts.maxBytes {
		return 0, errors.New("plugin: GitHub ZIP exceeds 256 MiB size limit")
	}
	if resp.ContentLength > 0 {
		tracker.setTotal(resp.ContentLength)
	}
	tracker.add(0, true)

	f, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	sr := newStallReader(resp.Body, opts.stallTimeout)
	defer sr.Close()

	var reader io.Reader = sr
	if opts.maxBytes > 0 {
		reader = io.LimitReader(sr, opts.maxBytes+1)
	}
	buf := make([]byte, 32*1024)
	var written int64
	for {
		nr, rerr := reader.Read(buf)
		if nr > 0 {
			nw, werr := f.Write(buf[:nr])
			written += int64(nw)
			tracker.add(int64(nw), false)
			if werr != nil {
				_ = f.Close()
				return written, werr
			}
			if nw != nr {
				_ = f.Close()
				return written, io.ErrShortWrite
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = f.Close()
			return written, rerr
		}
	}
	if err := f.Close(); err != nil {
		return written, err
	}
	tracker.add(0, true)
	return written, nil
}

func (g githubInstaller) downloadRangedToFile(ctx context.Context, endpoint, token string, resolved *resolvedAsset, destPath string, opts downloadOptions, tracker *progressTracker) (int64, error) {
	total := resolved.totalSize
	chunkSize := chooseChunkSize(total, opts.workers)
	if opts.cacheKey == "" {
		opts.cacheKey = fmt.Sprintf("%s|%d", endpoint, total)
	}
	partPath, statePath := resumePaths(opts)
	partFile, state, err := loadOrInitResume(partPath, statePath, total, chunkSize, resolved.etag)
	if err != nil {
		return 0, err
	}
	defer partFile.Close()

	if err := g.runRangedDownload(ctx, endpoint, token, resolved, partFile, statePath, state, opts, tracker, nil); err != nil {
		return 0, err
	}
	if err := partFile.Close(); err != nil {
		return 0, err
	}
	if err := copyOrMoveFile(partPath, destPath); err != nil {
		return 0, err
	}
	_ = os.Remove(statePath)
	tracker.add(0, true)
	return total, nil
}

func copyOrMoveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		_ = os.Remove(src)
	}
	return err
}

func (g githubInstaller) runRangedDownload(
	ctx context.Context,
	endpoint, token string,
	resolved *resolvedAsset,
	partFile *os.File,
	statePath string,
	state *resumeState,
	opts downloadOptions,
	tracker *progressTracker,
	onChunkReady func(index int),
) error {
	total := state.TotalSize
	chunkSize := state.ChunkSize
	numChunks := len(state.Completed)

	var pending []int
	var alreadyBytes int64
	for i, done := range state.Completed {
		start := int64(i) * chunkSize
		end := min(total-1, start+chunkSize-1)
		if done {
			alreadyBytes += end - start + 1
			if onChunkReady != nil {
				onChunkReady(i)
			}
		} else {
			pending = append(pending, i)
		}
	}
	if alreadyBytes > 0 {
		tracker.reset(alreadyBytes)
	}
	tracker.add(0, true)
	if len(pending) == 0 {
		return nil
	}

	dlCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		urlMu       sync.RWMutex
		currentURL  = resolved.directURL
		sendToken   = resolved.sendToken
		stateMu     sync.Mutex
		errMu       sync.Mutex
		firstErr    error
		recordError = func(err error) {
			errMu.Lock()
			if firstErr == nil {
				firstErr = err
			}
			errMu.Unlock()
			cancel()
		}
	)

	refreshDirectURL := func(rctx context.Context) error {
		if sendToken {
			return nil
		}
		refreshed, err := g.resolveAssetTarget(rctx, endpoint, token, total)
		if err != nil {
			return err
		}
		if refreshed.directResp != nil {
			_ = refreshed.directResp.Body.Close()
		}
		urlMu.Lock()
		currentURL = refreshed.directURL
		sendToken = refreshed.sendToken
		urlMu.Unlock()
		return nil
	}

	jobs := make(chan int, len(pending))
	for _, idx := range pending {
		jobs <- idx
	}
	close(jobs)

	workers := min(opts.workers, len(pending))
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if dlCtx.Err() != nil {
					return
				}
				start := int64(idx) * chunkSize
				end := min(total-1, start+chunkSize-1)
				expectedLen := end - start + 1
				var chunkData []byte
				var chunkErr error
				for attempt := 0; attempt < opts.chunkRetries; attempt++ {
					if dlCtx.Err() != nil {
						return
					}
					urlMu.RLock()
					u, useTok := currentURL, sendToken
					urlMu.RUnlock()

					chunkData, chunkErr = g.fetchChunk(dlCtx, u, useTok, token, start, end, expectedLen, opts.stallTimeout, tracker)
					if chunkErr == nil {
						break
					}
					if errors.Is(chunkErr, errRangeUnsupported) || dlCtx.Err() != nil {
						recordError(chunkErr)
						return
					}
					var httpErr *chunkHTTPError
					if errors.As(chunkErr, &httpErr) && (httpErr.status == http.StatusForbidden || httpErr.status == http.StatusGone) {
						_ = refreshDirectURL(dlCtx)
					}
					if attempt+1 < opts.chunkRetries {
						backoff := time.Duration(attempt+1) * 400 * time.Millisecond
						select {
						case <-time.After(backoff):
						case <-dlCtx.Done():
							return
						}
					}
				}
				if chunkErr != nil {
					recordError(chunkErr)
					return
				}
				if _, err := partFile.WriteAt(chunkData, start); err != nil {
					recordError(err)
					return
				}
				stateMu.Lock()
				state.Completed[idx] = true
				_ = saveResumeState(statePath, state)
				stateMu.Unlock()
				if onChunkReady != nil {
					onChunkReady(idx)
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Verify all chunks are marked complete.
	for i := 0; i < numChunks; i++ {
		if !state.Completed[i] {
			return errors.New("plugin: incomplete ranged download")
		}
	}
	return nil
}

type chunkHTTPError struct {
	status int
}

func (e *chunkHTTPError) Error() string {
	return fmt.Sprintf("plugin: chunk HTTP %d", e.status)
}

func (g githubInstaller) fetchChunk(ctx context.Context, rawURL string, sendToken bool, token string, start, end, expectedLen int64, stallTimeout time.Duration, tracker *progressTracker) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "mygo-player")
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	if sendToken && token != "" {
		req.Header.Set("Accept", "application/octet-stream")
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := g.directClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, g.wrapRequestError(ctx, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return nil, errRangeUnsupported
	}
	if resp.StatusCode != http.StatusPartialContent {
		return nil, &chunkHTTPError{status: resp.StatusCode}
	}

	sr := newStallReader(resp.Body, stallTimeout)
	defer sr.Close()

	var buf bytes.Buffer
	buf.Grow(int(expectedLen))
	tmp := make([]byte, 32*1024)
	var got int64
	for {
		n, rerr := sr.Read(tmp)
		if n > 0 {
			if got+int64(n) > expectedLen {
				tracker.add(-got, false)
				return nil, fmt.Errorf("plugin: chunk exceeded expected length (%d)", expectedLen)
			}
			buf.Write(tmp[:n])
			got += int64(n)
			tracker.add(int64(n), false)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			tracker.add(-got, false)
			return nil, rerr
		}
	}
	if got != expectedLen {
		tracker.add(-got, false)
		return nil, fmt.Errorf("plugin: chunk short read (%d/%d)", got, expectedLen)
	}
	return buf.Bytes(), nil
}

// openAssetStream returns an io.ReadCloser that streams a GitHub release asset
// using multi-threaded Range downloads with resume when supported, or falls
// back to a stall-timeout-protected single-connection stream.
func (g githubInstaller) openAssetStream(ctx context.Context, endpoint, token string, opts downloadOptions) (io.ReadCloser, error) {
	opts = opts.withDefaults()
	cleanStaleResumeFiles(opts.cacheDir)

	resolved, err := g.resolveAssetTarget(ctx, endpoint, token, opts.expectedSize)
	if err != nil {
		return nil, err
	}
	if !resolved.acceptRanges || resolved.totalSize < opts.minRangeSize {
		if resolved.directResp != nil {
			return newStallReader(resolved.directResp.Body, opts.stallTimeout), nil
		}
		return g.openSingleStream(ctx, resolved, token, opts.stallTimeout)
	}
	if resolved.directResp != nil {
		_ = resolved.directResp.Body.Close()
		resolved.directResp = nil
	}

	total := resolved.totalSize
	chunkSize := chooseChunkSize(total, opts.workers)
	if opts.cacheKey == "" {
		opts.cacheKey = fmt.Sprintf("%s|%d", endpoint, total)
	}
	partPath, statePath := resumePaths(opts)
	partFile, state, err := loadOrInitResume(partPath, statePath, total, chunkSize, resolved.etag)
	if err != nil {
		return g.openSingleStream(ctx, resolved, token, opts.stallTimeout)
	}

	pr, pw := io.Pipe()
	dlCtx, cancel := context.WithCancel(ctx)
	numChunks := len(state.Completed)

	var (
		mu       sync.Mutex
		cond     = sync.NewCond(&mu)
		ready    = make([]bool, numChunks)
		dlDone   bool
		dlErr    error
	)
	for i, done := range state.Completed {
		ready[i] = done
	}

	go func() {
		err := g.runRangedDownload(dlCtx, endpoint, token, resolved, partFile, statePath, state, opts, nil, func(idx int) {
			mu.Lock()
			ready[idx] = true
			cond.Broadcast()
			mu.Unlock()
		})
		mu.Lock()
		dlDone = true
		dlErr = err
		cond.Broadcast()
		mu.Unlock()
	}()

	go func() {
		defer func() {
			cancel()
			_ = partFile.Close()
		}()
		buf := make([]byte, 64*1024)
		var streamedAny bool
		for idx := 0; idx < numChunks; idx++ {
			mu.Lock()
			for !ready[idx] && !dlDone {
				cond.Wait()
			}
			isReady := ready[idx]
			err := dlErr
			mu.Unlock()

			if !isReady {
				if errors.Is(err, errRangeUnsupported) && !streamedAny {
					// Seamless single-connection fallback when Range is stripped.
					_ = partFile.Close()
					_ = os.Remove(partPath)
					_ = os.Remove(statePath)
					rc, fallbackErr := g.openSingleStream(dlCtx, resolved, token, opts.stallTimeout)
					if fallbackErr != nil {
						_ = pw.CloseWithError(fallbackErr)
						return
					}
					_, copyErr := io.Copy(pw, rc)
					_ = rc.Close()
					_ = pw.CloseWithError(copyErr)
					return
				}
				if err == nil {
					err = errors.New("plugin: incomplete ranged stream")
				}
				_ = pw.CloseWithError(err)
				return
			}

			start := int64(idx) * chunkSize
			end := min(total-1, start+chunkSize-1)
			remaining := end - start + 1
			offset := start
			for remaining > 0 {
				toRead := int(min(int64(len(buf)), remaining))
				n, rerr := partFile.ReadAt(buf[:toRead], offset)
				if n > 0 {
					streamedAny = true
					if _, werr := pw.Write(buf[:n]); werr != nil {
						_ = pw.CloseWithError(werr)
						return
					}
					offset += int64(n)
					remaining -= int64(n)
				}
				if rerr != nil && rerr != io.EOF {
					_ = pw.CloseWithError(rerr)
					return
				}
				if n == 0 && remaining > 0 {
					_ = pw.CloseWithError(io.ErrUnexpectedEOF)
					return
				}
			}
		}
		_ = partFile.Close()
		_ = os.Remove(partPath)
		_ = os.Remove(statePath)
		_ = pw.Close()
	}()

	return &cancelOnCloseReader{ReadCloser: pr, cancel: cancel}, nil
}

type cancelOnCloseReader struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnCloseReader) Close() error {
	c.cancel()
	return c.ReadCloser.Close()
}

func (g githubInstaller) openSingleStream(ctx context.Context, resolved *resolvedAsset, token string, stallTimeout time.Duration) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", resolved.directURL, nil)
	if err != nil {
		return nil, errors.New("plugin: invalid GitHub download URL")
	}
	req.Header.Set("User-Agent", "mygo-player")
	if resolved.sendToken && token != "" {
		req.Header.Set("Accept", "application/octet-stream")
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := g.directClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, g.wrapRequestError(ctx, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, githubHTTPStatusError(resp.StatusCode)
	}
	return newStallReader(resp.Body, stallTimeout), nil
}
