package main

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"mygo-player/internal/catalog"
	"mygo-player/pluginapi"
)

// cacheSource is a controllable source: each ID can block until released, fail
// a chosen number of times, or observe cancellation.
type cacheSource struct {
	*releaseRecorder
	mu          sync.Mutex
	calls       map[string]int
	active      int
	maxActive   int
	started     chan string
	gates       map[string]chan struct{}
	resolveFunc map[string]func(context.Context, int) (pluginapi.Media, error)
}

func newCacheSource() *cacheSource {
	return &cacheSource{
		releaseRecorder: &releaseRecorder{called: make(chan string, 32)},
		calls:           map[string]int{},
		started:         make(chan string, 32),
		gates:           map[string]chan struct{}{},
		resolveFunc:     map[string]func(context.Context, int) (pluginapi.Media, error){},
	}
}

func (s *cacheSource) Resolve(ctx context.Context, id, _ string) (pluginapi.Media, error) {
	s.mu.Lock()
	s.calls[id]++
	attempt := s.calls[id]
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	fn := s.resolveFunc[id]
	gate := s.gates[id]
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.mu.Unlock()
	}()
	select {
	case s.started <- id:
	default:
	}
	if fn != nil {
		return fn(ctx, attempt)
	}
	if gate != nil {
		select {
		case <-gate:
			return pluginapi.Media{URL: "https://example.invalid/" + id, SessionID: "session-" + id}, nil
		case <-ctx.Done():
			return pluginapi.Media{URL: "https://example.invalid/" + id, SessionID: id + "-late"}, ctx.Err()
		}
	}
	return pluginapi.Media{URL: "https://example.invalid/" + id, SessionID: "session-" + id}, nil
}

func (s *cacheSource) callCount(id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[id]
}

func (s *cacheSource) peak() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxActive
}

func (s *cacheSource) releasedIDs() []string {
	s.releaseRecorder.mu.Lock()
	defer s.releaseRecorder.mu.Unlock()
	return append([]string(nil), s.released...)
}

func waitCacheStarted(t *testing.T, src *cacheSource, id string) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case got := <-src.started:
			if got == id {
				return
			}
		case <-deadline:
			t.Fatalf("episode %q never started", id)
		}
	}
}

func waitCacheStatus(t *testing.T, c *episodeCache, ready, total int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r, n, _ := c.status(); r == ready && n == total {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	r, n, flight := c.status()
	t.Fatalf("cache status ready=%d total=%d flight=%q, want %d/%d", r, n, flight, ready, total)
}

func waitReleased(t *testing.T, src *cacheSource, id string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, got := range src.releasedIDs() {
			if got == id {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session %q was not released; released=%v", id, src.releasedIDs())
}

func waitCalls(t *testing.T, src *cacheSource, id string, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if src.callCount(id) >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("Resolve(%q) calls=%d, want >=%d", id, src.callCount(id), want)
}

// Background preparation is serialized, so a long transcode never races another.
func TestEpisodeCacheSerializesWindow(t *testing.T) {
	src := newCacheSource()
	src.gates["b"] = make(chan struct{})
	src.gates["c"] = make(chan struct{})
	c := newEpisodeCache(context.Background(), src, "")
	defer c.close()
	c.setWindow([]string{"b", "c"})
	waitCacheStarted(t, src, "b")
	select {
	case got := <-src.started:
		t.Fatalf("second Resolve started while first was blocked: %q", got)
	case <-time.After(80 * time.Millisecond):
	}
	close(src.gates["b"])
	waitCacheStarted(t, src, "c")
	close(src.gates["c"])
	waitCacheStatus(t, c, 2, 2)
	if peak := src.peak(); peak != 1 {
		t.Fatalf("peak concurrent Resolve=%d, want 1", peak)
	}
}

// Choosing the episode that is already downloading must adopt that exact
// in-flight result instead of canceling and resolving it again.
func TestEpisodeCacheForegroundReusesInflight(t *testing.T) {
	src := newCacheSource()
	src.gates["b"] = make(chan struct{})
	c := newEpisodeCache(context.Background(), src, "")
	defer c.close()
	c.setWindow([]string{"b", "c"})
	waitCacheStarted(t, src, "b")

	done := make(chan *preparedEpisode, 1)
	c.selectEpisode(context.Background(), "b", []string{"c"}, func(p *preparedEpisode, err error) {
		if err != nil {
			t.Errorf("foreground resolve: %v", err)
		}
		done <- p
	})
	close(src.gates["b"])
	var prep *preparedEpisode
	select {
	case prep = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("foreground never received the in-flight result")
	}
	if prep == nil || prep.media.SessionID != "session-b" {
		t.Fatalf("prepared=%+v", prep)
	}
	if got := src.callCount("b"); got != 1 {
		t.Fatalf("Resolve(b) calls=%d, want one in-flight attempt", got)
	}
	for _, id := range src.releasedIDs() {
		if id == "session-b" {
			t.Fatal("in-flight result was released instead of adopted")
		}
	}
	prep.close()
}

// Selecting another episode interrupts the background Resolve and releases the
// late session it returns instead of leaking it into the cache.
func TestEpisodeCacheSelectionPreemptsAndReclaimsLateResult(t *testing.T) {
	src := newCacheSource()
	src.gates["b"] = make(chan struct{}) // only cancellation completes it
	c := newEpisodeCache(context.Background(), src, "")
	defer c.close()
	c.setWindow([]string{"b", "c"})
	waitCacheStarted(t, src, "b")

	done := make(chan *preparedEpisode, 1)
	c.selectEpisode(context.Background(), "c", []string{"c", "d"}, func(p *preparedEpisode, err error) {
		if err != nil {
			t.Errorf("foreground resolve: %v", err)
		}
		done <- p
	})
	select {
	case prep := <-done:
		if prep == nil || prep.media.SessionID != "session-c" {
			t.Fatalf("prepared=%+v", prep)
		}
		prep.close()
	case <-time.After(3 * time.Second):
		t.Fatal("selected episode was not prepared after preemption")
	}
	waitReleased(t, src, "b-late")
	if got := src.callCount("b"); got != 1 {
		t.Fatalf("Resolve(b) calls=%d, want preempted once", got)
	}
}

// A window refresh must not cancel the foreground selection while it is the
// only reason its Resolve is still wanted.
func TestEpisodeCacheWindowRefreshKeepsForeground(t *testing.T) {
	src := newCacheSource()
	src.gates["b"] = make(chan struct{})
	c := newEpisodeCache(context.Background(), src, "")
	defer c.close()
	c.setWindow([]string{"b"})
	waitCacheStarted(t, src, "b")
	done := make(chan *preparedEpisode, 1)
	c.selectEpisode(context.Background(), "b", []string{"c"}, func(p *preparedEpisode, err error) {
		if err != nil {
			t.Errorf("foreground resolve: %v", err)
		}
		done <- p
	})
	c.setWindow(nil) // disabling autoplay must not drop the selected episode
	time.Sleep(40 * time.Millisecond)
	close(src.gates["b"])
	select {
	case prep := <-done:
		prep.close()
	case <-time.After(3 * time.Second):
		t.Fatal("window refresh canceled the selected episode")
	}
}

// A failed later episode is retried on its own timer after the rest of the
// window has been prepared, without any foreground request.
func TestEpisodeCacheRetriesFailedBackground(t *testing.T) {
	src := newCacheSource()
	src.resolveFunc["b"] = func(context.Context, int) (pluginapi.Media, error) {
		return pluginapi.Media{}, errors.New("transient transcode failure")
	}
	c := newEpisodeCacheWithRetry(context.Background(), src, "", []time.Duration{200 * time.Millisecond}, nil)
	defer c.close()
	c.setWindow([]string{"b", "c"})
	waitCacheStatus(t, c, 1, 2) // c is ready while b is waiting to retry
	if src.callCount("c") != 1 {
		t.Fatalf("Resolve(c) calls=%d, want 1", src.callCount("c"))
	}
	time.Sleep(80 * time.Millisecond)
	if got := src.callCount("b"); got != 1 {
		t.Fatalf("b retried too early: calls=%d", got)
	}
	src.mu.Lock()
	src.resolveFunc["b"] = nil // the retry succeeds
	src.mu.Unlock()
	waitCalls(t, src, "b", 2)
	waitCacheStatus(t, c, 2, 2)
}

// Selecting a failed episode must start a fresh attempt immediately, not wait
// for the background backoff timer.
func TestEpisodeCacheForegroundBypassesRetryBackoff(t *testing.T) {
	src := newCacheSource()
	src.resolveFunc["b"] = func(_ context.Context, attempt int) (pluginapi.Media, error) {
		if attempt == 1 {
			return pluginapi.Media{}, errors.New("first attempt fails")
		}
		return pluginapi.Media{SessionID: "session-b", URL: "https://example.invalid/b"}, nil
	}
	c := newEpisodeCacheWithRetry(context.Background(), src, "", []time.Duration{5 * time.Second}, nil)
	defer c.close()
	c.setWindow([]string{"b"})
	waitCalls(t, src, "b", 1)
	done := make(chan *preparedEpisode, 1)
	started := time.Now()
	c.selectEpisode(context.Background(), "b", nil, func(p *preparedEpisode, err error) {
		if err != nil {
			t.Errorf("foreground resolve: %v", err)
		}
		done <- p
	})
	select {
	case prep := <-done:
		if elapsed := time.Since(started); elapsed > time.Second {
			t.Fatalf("foreground retry waited for backoff: %v", elapsed)
		}
		prep.close()
	case <-time.After(2 * time.Second):
		t.Fatal("foreground selection did not retry the failed episode")
	}
	if got := src.callCount("b"); got != 2 {
		t.Fatalf("Resolve(b) calls=%d, want immediate second attempt", got)
	}
}

// Leaving the player or series stops retry timers: a closed cache never calls
// the source again, even after the backoff would have elapsed.
func TestEpisodeCacheCloseStopsRetries(t *testing.T) {
	src := newCacheSource()
	src.resolveFunc["b"] = func(context.Context, int) (pluginapi.Media, error) {
		return pluginapi.Media{}, errors.New("still failing")
	}
	c := newEpisodeCacheWithRetry(context.Background(), src, "", []time.Duration{80 * time.Millisecond}, nil)
	c.setWindow([]string{"b"})
	waitCalls(t, src, "b", 1)
	c.close()
	time.Sleep(350 * time.Millisecond)
	if got := src.callCount("b"); got != 1 {
		t.Fatalf("closed cache retried %d times", got)
	}
}

// Moving the window releases buffered sessions that fell behind the playhead.
func TestEpisodeCacheWindowMoveReleasesReady(t *testing.T) {
	src := newCacheSource()
	c := newEpisodeCache(context.Background(), src, "")
	defer c.close()
	c.setWindow([]string{"b"})
	waitCacheStatus(t, c, 1, 1)
	c.setWindow(nil)
	waitReleased(t, src, "session-b")
	waitCacheStatus(t, c, 0, 0)
}

func TestEpisodeWindowCoversNextTenEpisodes(t *testing.T) {
	eps := make([]catalog.Episode, 25)
	for i := range eps {
		eps[i] = catalog.Episode{ID: "e" + string(rune('a'+i)), Number: i + 1}
	}
	a := &app{playingEpisodes: eps, playingEpisode: eps[0]}
	got := a.episodeWindow(episodeCacheAheadMax)
	if len(got) != 10 || got[0] != "eb" || got[9] != "ek" {
		t.Fatalf("window=%v, want eb..ek", got)
	}
	a.playingEpisode = eps[20]
	if got := a.episodeWindow(episodeCacheAheadMax); len(got) != 4 || got[0] != "ev" || got[3] != "ey" {
		t.Fatalf("tail window=%v, want ev..ey", got)
	}
	a.playingEpisode = eps[24]
	if got := a.episodeWindow(episodeCacheAheadMax); len(got) != 0 {
		t.Fatalf("last episode window=%v, want empty", got)
	}
}

// A plugin may ignore cancellation and still return a session. Closing the
// scope must release that session and suppress delivery to the old selection.
func TestEpisodeCacheCloseReclaimsUncooperativeResult(t *testing.T) {
	src := newCacheSource()
	gate := make(chan struct{})
	src.resolveFunc["b"] = func(context.Context, int) (pluginapi.Media, error) {
		<-gate
		return pluginapi.Media{SessionID: "old-b", URL: "https://example.invalid/b"}, nil
	}
	c := newEpisodeCache(context.Background(), src, "")
	delivered := make(chan struct{}, 1)
	c.selectEpisode(context.Background(), "b", nil, func(p *preparedEpisode, _ error) {
		p.close()
		delivered <- struct{}{}
	})
	waitCacheStarted(t, src, "b")
	c.close()
	close(gate)
	waitReleased(t, src, "old-b")
	select {
	case <-delivered:
		t.Fatal("closed cache delivered a stale selection")
	case <-time.After(40 * time.Millisecond):
	}
}

func TestEpisodeCacheCanceledWaiterReleasesResult(t *testing.T) {
	src := newCacheSource()
	src.gates["b"] = make(chan struct{})
	c := newEpisodeCache(context.Background(), src, "")
	defer c.close()
	ctx, cancel := context.WithCancel(context.Background())
	delivered := make(chan struct{}, 1)
	c.selectEpisode(ctx, "b", nil, func(p *preparedEpisode, _ error) {
		p.close()
		delivered <- struct{}{}
	})
	waitCacheStarted(t, src, "b")
	cancel()
	close(src.gates["b"])
	waitReleased(t, src, "session-b")
	select {
	case <-delivered:
		t.Fatal("canceled waiter received the result")
	case <-time.After(40 * time.Millisecond):
	}
}

func TestEpisodeCacheBackgroundTimeoutRetriesAndReleasesPartial(t *testing.T) {
	src := newCacheSource()
	src.resolveFunc["b"] = func(_ context.Context, attempt int) (pluginapi.Media, error) {
		if attempt == 1 {
			return pluginapi.Media{SessionID: "partial-b"}, context.DeadlineExceeded
		}
		return pluginapi.Media{SessionID: "session-b", URL: "https://example.invalid/b"}, nil
	}
	c := newEpisodeCacheWithRetry(context.Background(), src, "", []time.Duration{40 * time.Millisecond}, nil)
	defer c.close()
	c.setWindow([]string{"b"})
	waitReleased(t, src, "partial-b")
	waitCalls(t, src, "b", 2)
	waitCacheStatus(t, c, 1, 1)
}

func TestEpisodeCachePermanentErrorsDoNotAutoRetry(t *testing.T) {
	for _, permanent := range []error{
		pluginapi.ErrAuthRequired, pluginapi.ErrAnonymousLimited, pluginapi.ErrContentUnavailable,
		pluginapi.ErrDRMProtected, pluginapi.ErrUnsupported, pluginapi.ErrClosed,
	} {
		t.Run(permanent.Error(), func(t *testing.T) {
			src := newCacheSource()
			src.resolveFunc["b"] = func(context.Context, int) (pluginapi.Media, error) {
				return pluginapi.Media{}, permanent
			}
			c := newEpisodeCacheWithRetry(context.Background(), src, "", []time.Duration{15 * time.Millisecond}, nil)
			defer c.close()
			c.setWindow([]string{"b", "c"})
			waitCacheStatus(t, c, 1, 2)
			time.Sleep(70 * time.Millisecond)
			if got := src.callCount("b"); got != 1 {
				t.Fatalf("permanent error retried %d times", got)
			}
		})
	}
}

// A permanent background failure is suppressed, but explicitly selecting that
// episode resets it and tries once more before reporting to the UI.
func TestEpisodeCacheForegroundResetsPermanentFailure(t *testing.T) {
	src := newCacheSource()
	src.resolveFunc["b"] = func(context.Context, int) (pluginapi.Media, error) {
		return pluginapi.Media{}, pluginapi.ErrAuthRequired
	}
	c := newEpisodeCacheWithRetry(context.Background(), src, "", []time.Duration{10 * time.Millisecond}, nil)
	defer c.close()
	c.setWindow([]string{"b"})
	waitCalls(t, src, "b", 1)
	time.Sleep(50 * time.Millisecond)
	if got := src.callCount("b"); got != 1 {
		t.Fatalf("permanent background error retried without selection: %d", got)
	}
	done := make(chan error, 1)
	c.selectEpisode(context.Background(), "b", nil, func(_ *preparedEpisode, err error) { done <- err })
	waitCalls(t, src, "b", 2)
	select {
	case err := <-done:
		if !errors.Is(err, pluginapi.ErrAuthRequired) {
			t.Fatalf("foreground error=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("foreground selection did not retry the failed episode")
	}
}

func TestEpisodeCacheEmptyRetryPolicyUsesDefaults(t *testing.T) {
	src := newCacheSource()
	src.resolveFunc["b"] = func(context.Context, int) (pluginapi.Media, error) {
		return pluginapi.Media{}, errors.New("temporary")
	}
	c := newEpisodeCacheWithRetry(context.Background(), src, "", nil, nil)
	defer c.close()
	c.setWindow([]string{"b", "c"})
	waitCacheStatus(t, c, 1, 2)
	if len(c.retryDelays) != len(defaultEpisodeRetryDelays) || c.retryDelays[0] != 2*time.Second {
		t.Fatalf("empty retry policy defaults=%v", c.retryDelays)
	}
}

func TestEpisodeCacheReadySelectionMovesTenEpisodeWindow(t *testing.T) {
	src := newCacheSource()
	c := newEpisodeCache(context.Background(), src, "")
	defer c.close()
	eps := make([]catalog.Episode, 25)
	for i := range eps {
		eps[i] = catalog.Episode{ID: string(rune('a' + i))}
	}
	a := &app{playingEpisodes: eps, playingEpisode: eps[0]}
	c.setWindow(a.episodeWindow(episodeCacheAheadMax))
	waitCacheStatus(t, c, 10, 10)
	// Skip from a to d: b and c leave the buffer, d is consumed without Resolve,
	// and the newly exposed k/l/m tail is prepared with the same serial worker.
	a.playingEpisode = eps[3]
	done := make(chan *preparedEpisode, 1)
	c.selectEpisode(context.Background(), "d", a.episodeWindow(episodeCacheAheadMax), func(p *preparedEpisode, err error) {
		if err != nil {
			t.Errorf("ready selection: %v", err)
		}
		done <- p
	})
	select {
	case prep := <-done:
		if prep == nil || prep.media.SessionID != "session-d" {
			t.Fatalf("prepared=%+v", prep)
		}
		prep.close()
	case <-time.After(3 * time.Second):
		t.Fatal("cached selection never delivered")
	}
	waitReleased(t, src, "session-b")
	waitReleased(t, src, "session-c")
	waitCacheStatus(t, c, 10, 10)
	if got := src.callCount("d"); got != 1 {
		t.Fatalf("cached d resolved %d times", got)
	}
	if src.callCount("a") != 0 || src.callCount("o") != 0 {
		t.Fatal("prepared media outside the ten-episode forward window")
	}
	if src.peak() != 1 {
		t.Fatalf("concurrent Resolve=%d", src.peak())
	}
}

// The host cache is scoped to source, series and explicit quality. Auto-picked
// labels must not churn it; every real scope change closes the old worker.
func TestEnsureEpisodeCacheScopes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &app{ctx: ctx, quality: "自动", source: "p", playingSeries: catalog.Series{ID: "s"}}
	first := a.ensureEpisodeCache()
	a.quality = "1080p" // an auto-selected label, not a pinned choice
	if got := a.ensureEpisodeCache(); got != first {
		t.Fatal("auto quality label reset the cache")
	}
	a.qualityChosen = true
	second := a.ensureEpisodeCache()
	if second == first {
		t.Fatal("explicit quality did not reset the cache")
	}
	a.playingSeries.ID = "s2"
	third := a.ensureEpisodeCache()
	if third == second {
		t.Fatal("series change did not reset the cache")
	}
	a.source = "q"
	fourth := a.ensureEpisodeCache()
	if fourth == third {
		t.Fatal("source change did not reset the cache")
	}
	for _, old := range []*episodeCache{first, second, third} {
		old.mu.Lock()
		closed := old.closed
		old.mu.Unlock()
		if !closed {
			t.Fatal("superseded cache worker still open")
		}
	}
	a.clearPreloads()
	fourth.mu.Lock()
	defer fourth.mu.Unlock()
	if !fourth.closed || a.episodeCache != nil {
		t.Fatal("clearPreloads retained the cache")
	}
}

func TestResolveQualityOnlyPinsExplicitChoice(t *testing.T) {
	a := &app{quality: "1080p"}
	if got := a.resolveQuality(); got != "" {
		t.Fatalf("auto-selected label resolved as %q", got)
	}
	a.qualityChosen = true
	if got := a.resolveQuality(); got != "1080p" {
		t.Fatalf("explicit quality resolved as %q", got)
	}
	a.quality = "自动"
	if got := a.resolveQuality(); got != "" {
		t.Fatalf("explicit auto resolved as %q", got)
	}
}

func TestEpisodeCacheAheadForDuration(t *testing.T) {
	cases := []struct {
		name string
		dur  time.Duration
		min  int
		max  int
	}{
		{name: "unknown zero", dur: 0, min: 2, max: 3},
		{name: "negative", dur: -10 * time.Second, min: 2, max: 3},
		{name: "1 min short", dur: 1 * time.Minute, min: 10, max: 10},
		{name: "2 min short", dur: 2 * time.Minute, min: 10, max: 10},
		{name: "9 min mid", dur: 9 * time.Minute, min: 4, max: 5},
		{name: "10 min mid", dur: 10 * time.Minute, min: 4, max: 5},
		{name: "20 min long", dur: 20 * time.Minute, min: 2, max: 2},
		{name: "25 min long", dur: 25 * time.Minute, min: 2, max: 2},
		{name: "30 min extra long", dur: 30 * time.Minute, min: 1, max: 2},
		{name: "60 min extra long", dur: 60 * time.Minute, min: 1, max: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := episodeCacheAheadForDuration(tc.dur)
			if got < tc.min || got > tc.max {
				t.Fatalf("episodeCacheAheadForDuration(%v) = %d, want [%d, %d]", tc.dur, got, tc.min, tc.max)
			}
		})
	}
}

func TestDynamicWindowExpandsShrinksAndUpdatesProgress(t *testing.T) {
	src := newCacheSource()
	eps := make([]catalog.Episode, 15)
	for i := range eps {
		eps[i] = catalog.Episode{ID: string(rune('a' + i)), Number: i + 1}
	}
	var changeMu sync.Mutex
	changes := 0
	c := newEpisodeCacheWithRetry(context.Background(), src, "", nil, func() {
		changeMu.Lock()
		changes++
		changeMu.Unlock()
	})
	defer c.close()

	a := &app{
		autoplay:        true,
		playingSeries:   catalog.Series{ID: "s1"},
		playingEpisodes: eps,
		playingEpisode:  eps[0],
		episodeCache:    c,
	}

	// Before duration is reported, conservative initial window is used.
	a.updateEpisodeWindow()
	waitCacheStatus(t, c, episodeCacheAheadInitial, episodeCacheAheadInitial)
	if got := a.episodeCacheProgress(); got != "缓存 2/2 集" {
		t.Fatalf("initial progress = %q, want %q", got, "缓存 2/2 集")
	}

	// Short episode duration arrives -> window expands to 10 and downloads rest.
	a.syncEpisodeCacheDuration(2 * time.Minute)
	waitCacheStatus(t, c, 10, 10)
	if got := a.episodeCacheProgress(); got != "缓存 10/10 集" {
		t.Fatalf("expanded progress = %q, want %q", got, "缓存 10/10 集")
	}

	// Repeating the same duration must not churn or trigger extra notifications.
	changeMu.Lock()
	before := changes
	changeMu.Unlock()
	a.syncEpisodeCacheDuration(2 * time.Minute)
	time.Sleep(30 * time.Millisecond)
	changeMu.Lock()
	after := changes
	changeMu.Unlock()
	if after != before {
		t.Fatalf("unchanged ahead triggered %d extra notifications", after-before)
	}

	// Switching episode resets duration-known state; reporting a 25-min episode
	// shrinks the window back to 2 and releases evicted sessions.
	a.beginEpisodeSwitch()
	if a.episodeDurationKnown {
		t.Fatal("beginEpisodeSwitch must reset episodeDurationKnown")
	}
	a.syncEpisodeCacheDuration(25 * time.Minute)
	waitCacheStatus(t, c, 2, 2)
	if got := a.episodeCacheProgress(); got != "缓存 2/2 集" {
		t.Fatalf("shrunk progress = %q, want %q", got, "缓存 2/2 集")
	}
	for _, id := range []string{"session-d", "session-e", "session-f", "session-g", "session-h", "session-i", "session-j", "session-k"} {
		waitReleased(t, src, id)
	}

	// Leaving playback / switching series clears cache and resets dynamic state.
	a.clearPreloads()
	if a.episodeCacheAhead != 0 || a.episodeDurationKnown {
		t.Fatalf("clearPreloads did not reset dynamic state: ahead=%d known=%v", a.episodeCacheAhead, a.episodeDurationKnown)
	}
	waitReleased(t, src, "session-b")
	waitReleased(t, src, "session-c")
}

type prefetchRecordingSource struct {
	*cacheSource
	prefMu        sync.Mutex
	prefetchCalls []string
	fgCalls       []string
}

func (s *prefetchRecordingSource) Resolve(ctx context.Context, id, quality string) (pluginapi.Media, error) {
	s.prefMu.Lock()
	s.fgCalls = append(s.fgCalls, id)
	s.prefMu.Unlock()
	return s.cacheSource.Resolve(ctx, id, quality)
}

func (s *prefetchRecordingSource) ResolvePrefetch(ctx context.Context, id, quality string) (pluginapi.Media, error) {
	s.prefMu.Lock()
	s.prefetchCalls = append(s.prefetchCalls, id)
	s.prefMu.Unlock()
	return s.cacheSource.Resolve(ctx, id, quality)
}

func TestEpisodeCacheUsesResolvePrefetchAndReleasesOnCancel(t *testing.T) {
	src := &prefetchRecordingSource{cacheSource: newCacheSource()}
	src.gates["c"] = make(chan struct{}) // blocks until canceled when window shrinks
	c := newEpisodeCache(context.Background(), src, "")
	defer c.close()

	c.setWindow([]string{"b", "c"})
	waitCacheStarted(t, src.cacheSource, "b")
	waitCacheStarted(t, src.cacheSource, "c")

	// Shrink window while "c" is in-flight: "c" is canceled and its late session
	// must be released without leaking.
	c.setWindow([]string{"b"})
	waitReleased(t, src.cacheSource, "c-late")
	waitCacheStatus(t, c, 1, 1)

	// Foreground selection must call Resolve (not ResolvePrefetch).
	done := make(chan *preparedEpisode, 1)
	c.selectEpisode(context.Background(), "d", []string{"b"}, func(p *preparedEpisode, err error) {
		if err != nil {
			t.Errorf("foreground resolve: %v", err)
		}
		done <- p
	})
	select {
	case prep := <-done:
		prep.close()
	case <-time.After(3 * time.Second):
		t.Fatal("foreground resolve timed out")
	}

	src.prefMu.Lock()
	prefetchCalls := append([]string(nil), src.prefetchCalls...)
	fgCalls := append([]string(nil), src.fgCalls...)
	src.prefMu.Unlock()

	if len(prefetchCalls) != 2 || prefetchCalls[0] != "b" || prefetchCalls[1] != "c" {
		t.Fatalf("prefetchCalls = %v, want [b c]", prefetchCalls)
	}
	if len(fgCalls) != 1 || fgCalls[0] != "d" {
		t.Fatalf("fgCalls = %v, want [d]", fgCalls)
	}
}

func TestPreparedEpisodeLoopbackTTL(t *testing.T) {
	base := time.Now()
	for _, raw := range []string{
		"http://127.0.0.1:18080/session/index.m3u8",
		"http://localhost:18080/session/index.m3u8",
	} {
		p := &preparedEpisode{
			media:      pluginapi.Media{URL: raw},
			preparedAt: base,
		}
		if p.expired(base.Add(30 * time.Minute)) {
			t.Fatalf("%s expired at 30m, want 2h loopback TTL", raw)
		}
		if p.expired(base.Add(episodeLoopbackReadyTTL - time.Minute)) {
			t.Fatalf("%s expired before loopback TTL", raw)
		}
		if !p.expired(base.Add(episodeLoopbackReadyTTL + time.Minute)) {
			t.Fatalf("%s did not expire after loopback TTL", raw)
		}
	}

	remote := &preparedEpisode{
		media:      pluginapi.Media{URL: "https://example.invalid/video.mp4"},
		preparedAt: base,
	}
	if remote.expired(base.Add(episodeReadyTTL - time.Minute)) {
		t.Fatal("remote media expired before episodeReadyTTL")
	}
	if !remote.expired(base.Add(episodeReadyTTL + time.Minute)) {
		t.Fatal("remote media did not expire after episodeReadyTTL")
	}
}
