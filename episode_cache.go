package main

import (
	"context"
	"errors"
	"math"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"mygo-player/internal/plugins"
	"mygo-player/pluginapi"
)

const (
	episodeCacheAheadMax      = 10
	episodeCacheAheadMin      = 2
	episodeCacheAheadInitial  = 2
	episodeCacheTargetMinutes = 42.0
	episodeReadyTTL           = 25 * time.Minute
	episodeLoopbackReadyTTL   = 2 * time.Hour
	maxBackgroundAttempts     = 5
)

// episodeCacheAheadForDuration computes how many upcoming episodes to prefetch
// from the current episode's duration, targeting ~40-45 minutes of buffered
// playback. Before the player reports a positive duration, a conservative
// initial window avoids over-prefetching long-form episodes.
func episodeCacheAheadForDuration(d time.Duration) int {
	if d <= 0 {
		return episodeCacheAheadInitial
	}
	epMinutes := d.Minutes()
	if epMinutes <= 0 || math.IsNaN(epMinutes) || math.IsInf(epMinutes, 0) {
		return episodeCacheAheadInitial
	}
	ahead := int(math.Round(episodeCacheTargetMinutes / epMinutes))
	if ahead < episodeCacheAheadMin {
		return episodeCacheAheadMin
	}
	if ahead > episodeCacheAheadMax {
		return episodeCacheAheadMax
	}
	return ahead
}

func isLoopbackMediaURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (p *preparedEpisode) expired(now time.Time) bool {
	if p == nil || p.preparedAt.IsZero() {
		return false
	}
	ttl := episodeReadyTTL
	if isLoopbackMediaURL(p.media.URL) {
		ttl = episodeLoopbackReadyTTL
	}
	return now.Sub(p.preparedAt) > ttl
}

type prefetchResolver interface {
	ResolvePrefetch(context.Context, string, string) (pluginapi.Media, error)
}

// episodeCache owns queued and prepared media for one source/series/quality.
// One worker serializes Resolve; no source call or callback holds the mutex.
// Once delivered, a preparedEpisode belongs to the caller.
type episodeCache struct {
	mu           sync.Mutex
	ctx          context.Context
	cancel       context.CancelFunc
	source       plugins.Source
	quality      string
	wake         chan struct{}
	closed       bool
	order        []string
	wanted       map[string]bool
	ready        map[string]*preparedEpisode
	failures     map[string]episodeRetry
	retryDelays  []time.Duration
	flight       string
	flightCancel context.CancelFunc
	request      *episodeRequest
	// interrupted marks a Resolve stopped only to prioritize another selection.
	interrupted bool
	onChange    func()
}

type episodeRetry struct {
	attempts int
	at       time.Time
	terminal bool
}
type episodeRequest struct {
	ctx  context.Context
	id   string
	done func(*preparedEpisode, error)
}

var defaultEpisodeRetryDelays = []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second}

func newEpisodeCache(ctx context.Context, source plugins.Source, quality string) *episodeCache {
	return newEpisodeCacheWithRetry(ctx, source, quality, defaultEpisodeRetryDelays, nil)
}

func newEpisodeCacheWithRetry(ctx context.Context, source plugins.Source, quality string, delays []time.Duration, onChange func()) *episodeCache {
	if len(delays) == 0 {
		delays = defaultEpisodeRetryDelays
	}
	ctx, cancel := context.WithCancel(ctx)
	c := &episodeCache{ctx: ctx, cancel: cancel, source: source, quality: quality, wake: make(chan struct{}, 1), wanted: map[string]bool{}, ready: map[string]*preparedEpisode{}, failures: map[string]episodeRetry{}, retryDelays: append([]time.Duration(nil), delays...), onChange: onChange}
	go c.run()
	return c
}

func (c *episodeCache) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *episodeCache) setWindow(ids []string) {
	c.mu.Lock()
	changed := c.setWindowLocked(ids)
	c.mu.Unlock()
	if changed {
		c.notify()
	}
	c.signal()
}

// setWindowLocked excludes the playing episode and releases everything outside
// the forward window, retaining a foreground request even while it resolves.
func (c *episodeCache) setWindowLocked(ids []string) bool {
	changed := !slices.Equal(c.order, ids)
	c.order = append([]string(nil), ids...)
	c.wanted = make(map[string]bool, len(ids))
	for _, id := range ids {
		c.wanted[id] = true
	}
	for id, p := range c.ready {
		if !c.needed(id) {
			delete(c.ready, id)
			p.close()
			changed = true
		}
	}
	for id := range c.failures {
		if !c.wanted[id] {
			delete(c.failures, id)
		}
	}
	if c.flightCancel != nil && !c.needed(c.flight) {
		c.interrupted = true
		c.flightCancel()
	}
	return changed
}

// takeReady atomically claims an already-prepared, non-expired episode and
// advances the forward cache window without waiting on the background worker.
func (c *episodeCache) takeReady(id string, window []string) *preparedEpisode {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	now := time.Now()
	p := c.ready[id]
	if p == nil || p.expired(now) {
		if p != nil {
			delete(c.ready, id)
			p.close()
		}
		c.mu.Unlock()
		return nil
	}
	delete(c.ready, id)
	delete(c.failures, id)
	c.request = nil
	c.setWindowLocked(window)
	c.mu.Unlock()
	c.notify()
	c.signal()
	return p
}

// selectEpisode atomically moves the window and replaces the foreground waiter.
// A matching Resolve survives; other work yields before the next Resolve.
func (c *episodeCache) selectEpisode(ctx context.Context, id string, window []string, done func(*preparedEpisode, error)) {
	c.mu.Lock()
	c.request = &episodeRequest{ctx: ctx, id: id, done: done}
	delete(c.failures, id)
	c.setWindowLocked(window)
	if c.flightCancel != nil && c.flight != id {
		c.interrupted = true
		c.flightCancel()
	}
	c.mu.Unlock()
	c.signal()
}

func (c *episodeCache) needed(id string) bool {
	return c.wanted[id] || (c.request != nil && c.request.ctx.Err() == nil && c.request.id == id)
}

func (c *episodeCache) close() {
	c.mu.Lock()
	c.closed = true
	c.cancel()
	if c.flightCancel != nil {
		c.flightCancel()
	}
	for id, p := range c.ready {
		delete(c.ready, id)
		p.close()
	}
	c.request = nil
	c.mu.Unlock()
	c.signal()
}

// notify lets the host refresh progress text without holding the cache lock.
func (c *episodeCache) notify() {
	c.mu.Lock()
	fn := c.onChange
	closed := c.closed
	c.mu.Unlock()
	if fn != nil && !closed {
		fn()
	}
}

func (c *episodeCache) status() (ready, total int, flight string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.wanted {
		if c.ready[id] != nil {
			ready++
		}
	}
	return ready, len(c.wanted), c.flight
}

func (c *episodeCache) run() {
	for {
		c.mu.Lock()
		if c.closed || c.ctx.Err() != nil {
			for id, p := range c.ready {
				delete(c.ready, id)
				p.close()
			}
			c.mu.Unlock()
			return
		}
		now := time.Now()
		for id, p := range c.ready {
			if p.expired(now) {
				delete(c.ready, id)
				p.close()
			}
		}
		req := c.liveRequest()
		if req != nil && c.ready[req.id] != nil {
			p := c.ready[req.id]
			delete(c.ready, req.id)
			c.request = nil
			c.mu.Unlock()
			req.done(p, nil)
			continue
		}
		id := ""
		var retryAt time.Time
		foreground := req != nil
		if foreground {
			id = req.id
		} else {
			for _, candidate := range c.order {
				if c.ready[candidate] != nil {
					continue
				}
				retry := c.failures[candidate]
				if retry.terminal {
					continue
				}
				if !retry.at.After(now) {
					id = candidate
					break
				}
				if retryAt.IsZero() || retry.at.Before(retryAt) {
					retryAt = retry.at
				}
			}
		}
		if id == "" {
			c.mu.Unlock()
			// No timer exists while idle; waking or closing always stops retry timers.
			var timer *time.Timer
			var retry <-chan time.Time
			if !retryAt.IsZero() {
				timer = time.NewTimer(time.Until(retryAt))
				retry = timer.C
			}
			select {
			case <-c.wake:
			case <-c.ctx.Done():
			case <-retry:
			}
			if timer != nil {
				timer.Stop()
			}
			continue
		}
		ctx, cancel := context.WithTimeout(c.ctx, 4*time.Minute)
		c.flight = id
		c.flightCancel = cancel
		c.interrupted = false
		c.mu.Unlock()
		c.notify()

		p, err := c.resolve(ctx, id, foreground)
		cancel()
		c.mu.Lock()
		c.flight = ""
		c.flightCancel = nil
		interrupted := c.interrupted
		c.interrupted = false
		req = c.liveRequest()
		if c.closed || !c.needed(id) {
			c.mu.Unlock()
			p.close()
			continue
		}
		if err != nil {
			// Cancellation from a selection is scheduling, not a source failure.
			if interrupted && errors.Is(err, context.Canceled) {
				c.mu.Unlock()
				c.notify()
				continue
			}
			previous := c.failures[id]
			attempts := previous.attempts + 1
			delay := c.retryDelays[min(previous.attempts, len(c.retryDelays)-1)]
			// Keep the immediately next episode (N+1) retrying quickly so later
			// episodes don't fill the cache while N+1 stays uncached.
			if len(c.order) > 0 && c.order[0] == id && delay > 5*time.Second {
				delay = 5 * time.Second
			}
			terminal := !retryableBackgroundPlayback(err) || attempts >= maxBackgroundAttempts
			c.failures[id] = episodeRetry{attempts: attempts, at: time.Now().Add(delay), terminal: terminal}
			if req != nil && req.id == id {
				c.request = nil
				c.mu.Unlock()
				req.done(nil, err)
			} else {
				c.mu.Unlock()
			}
			c.notify()
			continue
		}
		delete(c.failures, id)
		if req != nil && req.id == id {
			c.request = nil
			c.mu.Unlock()
			req.done(p, nil)
		} else {
			if old := c.ready[id]; old != nil {
				old.close()
			}
			c.ready[id] = p
			c.mu.Unlock()
			c.notify()
		}
	}
}

// liveRequest is called with mu held. Canceling a waiter never cancels matching
// background media that is still inside the desired forward window.
func (c *episodeCache) liveRequest() *episodeRequest {
	if c.request != nil && c.request.ctx.Err() != nil {
		c.request = nil
	}
	return c.request
}

// Background timeouts can recover on the next attempt; source classification
// errors such as authentication and unsupported media require user action.
func retryableBackgroundPlayback(err error) bool {
	for _, permanent := range []error{
		context.Canceled, pluginapi.ErrUnsupported, pluginapi.ErrClosed,
		pluginapi.ErrProtocol, pluginapi.ErrInvalidOptions, pluginapi.ErrNotFound,
		pluginapi.ErrEndOfList, pluginapi.ErrAnonymousLimited, pluginapi.ErrAuthRequired,
		pluginapi.ErrContentUnavailable, pluginapi.ErrDRMProtected,
		plugins.ErrWorkerExited,
	} {
		if errors.Is(err, permanent) {
			return false
		}
	}
	return true
}

func (c *episodeCache) resolve(ctx context.Context, id string, foreground bool) (*preparedEpisode, error) {
	for attempt := 0; ; attempt++ {
		var (
			media pluginapi.Media
			err   error
		)
		if !foreground {
			if pr, ok := c.source.(prefetchResolver); ok {
				media, err = pr.ResolvePrefetch(ctx, id, c.quality)
			} else {
				media, err = c.source.Resolve(ctx, id, c.quality)
			}
		} else {
			media, err = c.source.Resolve(ctx, id, c.quality)
		}
		p := &preparedEpisode{media: media, source: c.source, preparedAt: time.Now()}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil {
			return p, nil
		}
		// Some plugins return a session alongside an error, including cancellation.
		p.close()
		if !foreground || attempt > 0 || ctx.Err() != nil || !retryablePlayback(err) {
			return nil, err
		}
		timer := time.NewTimer(900 * time.Millisecond)
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
}
