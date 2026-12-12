package repository

import (
	"context"
	"strings"
	"sync"
	"time"
)

const (
	// cacheTTL bounds staleness. Session closes invalidate entries earlier.
	cacheTTL = time.Minute
	// A plan restriction should not consume another credit on every poll.
	// Allow a later recheck in case the provider changes the entitlement.
	forbiddenTTL = 15 * time.Minute
	// sharedFetchTimeout bounds a coalesced call that outlives its callers,
	// including a wait for the next credit minute.
	sharedFetchTimeout = 2 * time.Minute
	// maxLoadAttempts bounds refetches when a session closes mid-request.
	maxLoadAttempts = 3
)

type entry struct {
	resp      *response
	fetchedAt time.Time // when the provider call started
}

type flight struct {
	done chan struct{}
	entry
	err error
}

// Entitlements are specific to the endpoint and instrument, independent
// of the requested window or indicator calculation parameters.
type resource struct {
	endpoint, symbol string
}

func (r request) resource() resource {
	return resource{endpoint: r.endpoint, symbol: strings.ToUpper(r.query.Get(paramSymbol))}
}

// cache holds successful responses briefly and coalesces identical calls.
type cache struct {
	mu          sync.Mutex
	ctx         context.Context
	cancel      context.CancelFunc
	workers     sync.WaitGroup
	entries     map[string]entry
	flights     map[string]*flight
	lastSweep   time.Time
	keyRejected bool // the API key is immutable for this client's lifetime
	forbidden   map[resource]time.Time
	live        map[string]liveWindow
}

func newCache() *cache {
	ctx, cancel := context.WithCancel(context.Background())
	return &cache{
		ctx: ctx, cancel: cancel, entries: map[string]entry{}, flights: map[string]*flight{},
		forbidden: map[resource]time.Time{}, live: map[string]liveWindow{},
	}
}

// Close cancels shared provider requests and waits for them to finish.
// Concurrent and repeated calls are safe. Later loads return context.Canceled.
func (d *Daily) Close() {
	c := d.cache
	// Serialize cancellation with the last possible workers.Go.
	c.mu.Lock()
	c.cancel()
	c.mu.Unlock()
	c.workers.Wait()
}

// load returns a response for req whose start time satisfies valid.
func (d *Daily) load(ctx context.Context, req request, valid func(time.Time) bool) (entry, error) {
	// Requests outside a plan, such as earliest_timestamp, arrive without a key.
	req = req.withKey()
	for range maxLoadAttempts {
		cached, f, err := d.lookup(req, valid)
		if f == nil {
			return cached, err
		}
		select {
		case <-ctx.Done():
			return entry{}, ctx.Err()
		case <-f.done:
		}
		if f.err != nil {
			return entry{}, f.err
		}
		if valid(f.fetchedAt) {
			return f.entry, nil
		}
	}
	return entry{}, reasonError(ErrUnavailable, "a session closed during the request")
}

// lookup returns a usable cached entry, or a flight to wait for.
func (d *Daily) lookup(req request, valid func(time.Time) bool) (entry, *flight, error) {
	c := d.cache
	now := d.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ctx.Err(); err != nil {
		return entry{}, nil, err
	}
	if e, ok := c.entries[req.key]; ok {
		if now.Sub(e.fetchedAt) < cacheTTL && valid(e.fetchedAt) {
			return e, nil, nil
		}
		delete(c.entries, req.key)
	}
	if f, ok := c.flights[req.key]; ok {
		return entry{}, f, nil
	}
	f := &flight{done: make(chan struct{})}
	c.flights[req.key] = f
	c.workers.Go(func() { d.run(req, f) })
	return entry{}, f, nil
}

// run performs a coalesced call independently of any single caller.
func (d *Daily) run(req request, f *flight) {
	ctx, cancel := context.WithTimeout(d.cache.ctx, sharedFetchTimeout)
	defer cancel()
	f.resp, f.fetchedAt, f.err = d.fetch(ctx, req)
	c := d.cache
	c.mu.Lock()
	delete(c.flights, req.key)
	if f.err == nil {
		c.entries[req.key] = f.entry
	}
	c.sweep(d.now())
	c.mu.Unlock()
	close(f.done)
}

// sweep drops expired entries at most once per TTL. Callers hold mu.
func (c *cache) sweep(now time.Time) {
	if now.Sub(c.lastSweep) < cacheTTL {
		return
	}
	c.lastSweep = now
	for key, e := range c.entries {
		if now.Sub(e.fetchedAt) >= cacheTTL {
			delete(c.entries, key)
		}
	}
	for symbol, window := range c.live {
		if !now.Before(window.until) {
			delete(c.live, symbol)
		}
	}
	for key, until := range c.forbidden {
		if !now.Before(until) {
			delete(c.forbidden, key)
		}
	}
}
