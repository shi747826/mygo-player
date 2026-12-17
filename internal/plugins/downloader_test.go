package plugins

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func parseByteRangeHeader(h string, total int64) (int64, int64, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(h), "bytes=")
	if !ok {
		return 0, 0, false
	}
	s, e, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, 0, false
	}
	start, err1 := strconv.ParseInt(s, 10, 64)
	end, err2 := strconv.ParseInt(e, 10, 64)
	if err1 != nil || err2 != nil || start < 0 || end < start || end >= total {
		return 0, 0, false
	}
	return start, end, true
}

func TestDownloadAssetRangedWithRedirectAndProgress(t *testing.T) {
	payload := make([]byte, 1200<<10) // 1.2 MiB (> 512 KiB)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	var rangeRequests atomic.Int32
	var cdnSawAuth atomic.Bool

	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			cdnSawAuth.Store(true)
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"v1"`)
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			return
		}
		if rng := r.Header.Get("Range"); rng != "" {
			start, end, ok := parseByteRangeHeader(rng, int64(len(payload)))
			if !ok {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			rangeRequests.Add(1)
			chunk := payload[start : end+1]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(chunk)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer cdn.Close()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, cdn.URL+"/asset.zip", http.StatusFound)
	}))
	defer api.Close()

	g := githubInstaller{
		client:   api.Client(),
		apiBase:  api.URL,
		maxBytes: MaxPackageSize,
		timeout:  30 * time.Second,
	}
	dest := filepath.Join(t.TempDir(), "out.zip")
	var progressMu sync.Mutex
	var progressEvents []DownloadProgress

	n, err := g.downloadAssetToFile(t.Context(), api.URL+"/repos/o/r/releases/assets/1", "secret-token", dest, downloadOptions{
		cacheDir:     t.TempDir(),
		expectedSize: int64(len(payload)),
		maxBytes:     MaxPackageSize,
		minRangeSize: 256 << 10,
		workers:      4,
		onProgress: func(p DownloadProgress) {
			progressMu.Lock()
			progressEvents = append(progressEvents, p)
			progressMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("downloadAssetToFile failed: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("downloaded %d bytes, want %d", n, len(payload))
	}
	if cdnSawAuth.Load() {
		t.Fatal("Authorization header leaked to redirected CDN")
	}
	if rangeRequests.Load() < 2 {
		t.Fatalf("expected multi-chunk range requests, got %d", rangeRequests.Load())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatal("downloaded payload mismatch")
	}
	progressMu.Lock()
	defer progressMu.Unlock()
	if len(progressEvents) == 0 {
		t.Fatal("expected progress callbacks")
	}
	last := progressEvents[len(progressEvents)-1]
	if last.DownloadedBytes != int64(len(payload)) || last.TotalBytes != int64(len(payload)) {
		t.Fatalf("final progress = %+v, want %d/%d", last, len(payload), len(payload))
	}
}

func TestDownloadAssetResumeAndChunkRetry(t *testing.T) {
	payload := make([]byte, 1024<<10) // 1 MiB -> 4 chunks of 256 KiB
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	var failLastChunk atomic.Bool
	failLastChunk.Store(true)

	var mu sync.Mutex
	requestedOffsets := map[int64]int{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"resume-etag"`)
		if r.Method == http.MethodHead {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Header.Get("Range") == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			return
		}
		start, end, ok := parseByteRangeHeader(r.Header.Get("Range"), int64(len(payload)))
		if !ok {
			http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		mu.Lock()
		requestedOffsets[start]++
		mu.Unlock()
		if failLastChunk.Load() && start >= 768<<10 {
			http.Error(w, "transient error", http.StatusInternalServerError)
			return
		}
		chunk := payload[start : end+1]
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(chunk)
	}))
	defer srv.Close()

	g := githubInstaller{
		client:   srv.Client(),
		apiBase:  srv.URL,
		maxBytes: MaxPackageSize,
		timeout:  30 * time.Second,
	}
	cacheDir := t.TempDir()
	dest := filepath.Join(t.TempDir(), "resumed.zip")
	opts := downloadOptions{
		cacheDir:     cacheDir,
		cacheKey:     "resume-test-key",
		expectedSize: int64(len(payload)),
		maxBytes:     MaxPackageSize,
		minRangeSize: 256 << 10,
		workers:      2,
		chunkRetries: 1, // fail fast on attempt 1 so resume state is left on disk
	}
	if _, err := g.downloadAssetToFile(t.Context(), srv.URL+"/repos/o/r/releases/assets/9", "", dest, opts); err == nil {
		t.Fatal("expected first download attempt to fail on last chunk")
	}

	// Reset counter and allow last chunk to succeed.
	mu.Lock()
	requestedOffsets = map[int64]int{}
	mu.Unlock()
	failLastChunk.Store(false)

	n, err := g.downloadAssetToFile(t.Context(), srv.URL+"/repos/o/r/releases/assets/9", "", dest, opts)
	if err != nil {
		t.Fatalf("resumed download failed: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("resumed size = %d, want %d", n, len(payload))
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatal("resumed file content mismatch")
	}
	mu.Lock()
	reDownloaded := len(requestedOffsets)
	mu.Unlock()
	if reDownloaded >= 4 {
		t.Fatalf("expected resume to skip already completed chunks, but requested %d offsets", reDownloaded)
	}
}

func TestDownloadAssetFallbackWhenRangeIgnored(t *testing.T) {
	payload := make([]byte, 600<<10)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}
	var fullHits atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		// Always ignore Range and return 200 OK (simulates stripping proxy).
		fullHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer cdn.Close()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, cdn.URL+"/file.bin", http.StatusFound)
	}))
	defer api.Close()

	g := githubInstaller{client: api.Client(), apiBase: api.URL, maxBytes: MaxPackageSize, timeout: 30 * time.Second}
	dest := filepath.Join(t.TempDir(), "fallback.bin")
	n, err := g.downloadAssetToFile(t.Context(), api.URL+"/repos/o/r/releases/assets/2", "", dest, downloadOptions{
		cacheDir:     t.TempDir(),
		expectedSize: int64(len(payload)),
		minRangeSize: 256 << 10,
		workers:      4,
	})
	if err != nil {
		t.Fatalf("fallback download failed: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("fallback size = %d, want %d", n, len(payload))
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, payload) {
		t.Fatal("fallback content mismatch")
	}
	if fullHits.Load() < 1 {
		t.Fatal("expected single-connection fallback request")
	}
}

func TestDownloadAssetStallTimeout(t *testing.T) {
	stallDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1048576")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial-data"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-stallDone:
		}
	}))
	defer func() {
		close(stallDone)
		srv.Close()
	}()

	g := githubInstaller{client: srv.Client(), apiBase: srv.URL, maxBytes: MaxPackageSize, timeout: 10 * time.Second}
	dest := filepath.Join(t.TempDir(), "stalled.zip")
	start := time.Now()
	_, err := g.downloadAssetToFile(t.Context(), srv.URL+"/repos/o/r/releases/assets/3", "", dest, downloadOptions{
		cacheDir:     t.TempDir(),
		stallTimeout: 120 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrDownloadStalled) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected ErrDownloadStalled wrapping DeadlineExceeded, got: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("stall timeout took too long: %v", elapsed)
	}
}

func TestPlayerReleaseSourceDeltasAndRangedStream(t *testing.T) {
	const prefix = "/repos/owner/player/releases/"
	const target = "update-windows-amd64"
	deltaPayload := make([]byte, 700<<10)
	if _, err := rand.Read(deltaPayload); err != nil {
		t.Fatal(err)
	}
	var rangeHits atomic.Int32
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case prefix + "latest":
			fmt.Fprintf(w, `{"tag_name":"v1.2.4","assets":[
				{"name":%q,"url":%q,"size":100},
				{"name":%q,"url":%q,"size":7},
				{"name":%q,"url":%q,"size":%d}
			]}`,
				target+".json", base+prefix+"assets/1",
				target+".tar.gz", base+prefix+"assets/2",
				target+"-from-1.2.3.delta", base+prefix+"assets/3", len(deltaPayload),
			)
		case prefix + "assets/1":
			fmt.Fprintf(w, `{"version":"1.2.4","url":%q,"size":7,"signature":"sig-full","deltas":[{"from":"1.2.3","url":%q,"size":%d,"signature":"sig-delta"}]}`,
				target+".tar.gz", target+"-from-1.2.3.delta", len(deltaPayload))
		case prefix + "assets/3":
			w.Header().Set("Accept-Ranges", "bytes")
			if r.Method == http.MethodHead {
				w.Header().Set("Content-Length", strconv.Itoa(len(deltaPayload)))
				w.WriteHeader(http.StatusOK)
				return
			}
			if rng := r.Header.Get("Range"); rng != "" {
				start, end, ok := parseByteRangeHeader(rng, int64(len(deltaPayload)))
				if !ok {
					http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
					return
				}
				rangeHits.Add(1)
				chunk := deltaPayload[start : end+1]
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(deltaPayload)))
				w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(chunk)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(deltaPayload)))
			_, _ = w.Write(deltaPayload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base = srv.URL

	source := PlayerReleaseSource("https://github.com/owner/player")
	source.github.apiBase = base
	source.github.client = srv.Client()
	source.github.goos, source.github.goarch = "windows", "amd64"
	source.github.credential = func(context.Context) string { return "" }
	source.github.cacheDir = t.TempDir()
	source.github.minRangeSize = 256 << 10

	manifestBody, err := source.Manifest(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer manifestBody.Close()

	var manifest struct {
		Version string              `json:"version"`
		URL     string              `json:"url"`
		Deltas  []playerUpdateDelta `json:"deltas"`
	}
	if err := json.NewDecoder(manifestBody).Decode(&manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Deltas) != 1 || manifest.Deltas[0].From != "1.2.3" || manifest.Deltas[0].URL != base+prefix+"assets/3" {
		t.Fatalf("unexpected deltas in manifest: %+v", manifest.Deltas)
	}

	rc, err := source.Open(t.Context(), manifest.Deltas[0].URL)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, deltaPayload) {
		t.Fatal("streamed delta payload mismatch")
	}
	if rangeHits.Load() < 2 {
		t.Fatalf("expected ranged stream requests, got %d", rangeHits.Load())
	}
}
