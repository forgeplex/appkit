package cache

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

// Loader fetches the authoritative value for key on a cache miss. It is called
// at most once at a time per key between invalidations (see [Cache.Get]). A
// loader returning ok=false is treated as a miss and not cached.
type Loader[V any] func(ctx context.Context, key string) (V, bool, error)

// Clock returns the current time. Injectable for deterministic tests; defaults
// to time.Now.
type Clock func() time.Time

// Stats is a snapshot of L1 cache health, exposed so that "admitting on stale
// data" is observable (ADR-0049 §4).
type Stats struct {
	// Entries is the number of live (non-expired) entries currently held.
	Entries int
	// Hits is the cumulative number of L1 hits.
	Hits int64
	// Misses counts L1 misses, including calls that joined another load.
	Misses int64
	// Invalidations is the cumulative number of successful invalidations.
	Invalidations int64
	// OldestEntryAge is the age since insertion of the oldest live entry.
	// It excludes source lag and load time. Zero when there are no entries.
	OldestEntryAge time.Duration
}

// HitRatio returns hits/(hits+misses) in [0,1], or 0 when no lookups have
// happened yet. Derived so that dashboards and alerts do not each reimplement
// the arithmetic differently (ADR-0049 §4: staleness must be observable).
func (s Stats) HitRatio() float64 {
	total := s.Hits + s.Misses
	if total == 0 {
		return 0
	}
	return float64(s.Hits) / float64(total)
}

// entry is one cached value with its expiry and insertion time.
type entry[V any] struct {
	val       V
	expiresAt time.Time
	storedAt  time.Time
}

// Cache is an L1 in-process TTL cache with singleflight de-duplication and an
// invalidation hook. It is the mechanism skeleton; TTL, invalidation policy,
// and whether to cache at all are domain decisions (ADR-0049 §5).
//
// A Cache is safe for concurrent use.
type Cache[V any] struct {
	mu      sync.Mutex
	entries map[string]entry[V]

	ttl    time.Duration
	jitter time.Duration
	now    Clock
	max    int // maximum entries; 0 means unbounded

	// onStats is an optional metric hook invoked after hits/misses/
	// invalidations. It must not block; implementations should be cheap.
	onStats func(hit, miss, invalidate bool, oldestAge time.Duration)

	// inflight de-duplicates concurrent loads of the same key.
	inflight map[string]*call[V] // protected by mu, alongside entries

	// counters track cumulative activity for Stats without contending on mu.
	counters counters
}

// call represents one in-flight load shared by concurrent waiters.
type call[V any] struct {
	done  chan struct{}
	val   V
	ok    bool
	err   error
	retry bool // loader failed because its own caller was canceled
}

// Config configures a [Cache]. Zero values select safe defaults only where the
// mechanism itself requires one; TTL is intentionally required (no default) so
// that a domain cannot accidentally cache forever or with an implicit lifetime.
type Config[V any] struct {
	// TTL is the lifetime of a cached value. Must be > 0.
	TTL time.Duration
	// MaxEntries bounds the L1 map. When exceeded, expired entries are swept
	// first; if still full, the map is cleared (a coarse but cheap policy the
	// skeleton can offer without presuming a domain eviction policy). 0 means
	// unbounded.
	MaxEntries int
	// Jitter spreads expiry within ±Jitter of TTL to avoid a thundering herd
	// of simultaneous expiries when many entries are stored together (e.g. a
	// cold start or a prefix invalidation). Each entry's effective lifetime is
	// uniform in [TTL-Jitter, TTL+Jitter]; Jitter must be >= 0 and < TTL. The
	// framework does not pick a default: spreading expiries is a load-shape
	// decision that belongs to the domain (ADR-0049 §5). 0 means no jitter.
	Jitter time.Duration
	// Now overrides the clock. Defaults to time.Now.
	Now Clock
	// OnStats is an optional metric hook. May be nil.
	OnStats func(hit, miss, invalidate bool, oldestAge time.Duration)
}

// New returns a Cache configured by cfg. It panics if cfg.TTL <= 0: the skeleton
// refuses to invent a lifetime for the domain.
func New[V any](cfg Config[V]) *Cache[V] {
	if cfg.TTL <= 0 {
		panic("cache: TTL must be > 0")
	}
	if cfg.Jitter < 0 {
		panic("cache: Jitter must be >= 0")
	}
	if cfg.Jitter >= cfg.TTL {
		panic("cache: Jitter must be < TTL (an entry must not expire before it is stored)")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Cache[V]{
		entries:  make(map[string]entry[V]),
		inflight: make(map[string]*call[V]),
		ttl:      cfg.TTL,
		jitter:   cfg.Jitter,
		now:      now,
		max:      cfg.MaxEntries,
		onStats:  cfg.OnStats,
	}
}

// expiry returns the expiry instant for a value stored at storedAt, spreading
// expiry within ±jitter of TTL. Jitter is drawn per entry from the configured
// clock so that a burst of stores does not share one expiry instant.
func (c *Cache[V]) expiry(storedAt time.Time) time.Time {
	if c.jitter <= 0 {
		return storedAt.Add(c.ttl)
	}
	// Spread in [-jitter, +jitter). Using nanosecond resolution of the clock
	// keeps this deterministic under an injected Clock without needing an
	// extra randomness source in the mechanism layer.
	spread := int64(c.jitter)
	offset := (storedAt.UnixNano() % (2 * spread)) - int64(c.jitter)
	return storedAt.Add(c.ttl + time.Duration(offset))
}

// Get returns the cached value for key, loading it via loader on a miss.
//
// Concurrent misses of the same key share a loader until invalidation.
// If the loader returns its caller's cancellation error, live waiters
// compete for one fresh load under their own contexts.
// A new load may start before the invalidated one has returned.
// A loader returning ok=false is not cached. loader must be non-nil.
func (c *Cache[V]) Get(ctx context.Context, key string, loader Loader[V]) (V, error) {
	var zero V
	if c == nil {
		return zero, ErrNilLoader
	}
	if loader == nil {
		return zero, ErrNilLoader
	}

	first := true
	for {
		now := c.now()
		c.mu.Lock()
		if e, hit := c.entries[key]; hit && e.expiresAt.After(now) {
			c.mu.Unlock()
			if first {
				c.recordStats(true, false, false, now.Sub(e.storedAt))
			}
			return e.val, nil
		}
		cl := c.inflight[key]
		if cl == nil {
			cl = &call[V]{done: make(chan struct{})}
			c.inflight[key] = cl
			c.mu.Unlock()
			return c.load(ctx, key, loader, cl, first)
		}
		c.mu.Unlock()
		if first {
			c.recordStats(false, true, false, 0)
			first = false
		}
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-cl.done:
		}
		if cl.retry {
			if err := ctx.Err(); err != nil {
				return zero, err
			}
			continue
		}
		if cl.err != nil {
			return zero, cl.err
		}
		if cl.ok {
			return cl.val, nil
		}
	}
}

// Only the load that still owns the slot may publish. Invalidation detaches
// the old slot without blocking on its loader. Existing waiters can still
// finish, while readers arriving after invalidation start a new load.
func (c *Cache[V]) load(ctx context.Context, key string, loader Loader[V], cl *call[V], first bool) (V, error) {
	defer func() {
		c.mu.Lock()
		if c.inflight[key] == cl {
			delete(c.inflight, key)
		}
		close(cl.done)
		c.mu.Unlock()
	}()
	if first {
		c.recordStats(false, true, false, 0)
	}
	cl.val, cl.ok, cl.err = loader(ctx, key)
	if cl.err != nil {
		// Publish before closing done. An independent upstream timeout
		// remains a shared error, so it cannot trigger a retry loop.
		if canceled := ctx.Err(); canceled != nil {
			cl.retry = errors.Is(cl.err, canceled) || errors.Is(cl.err, context.Cause(ctx))
		}
		var zero V
		return zero, cl.err
	}
	if cl.ok {
		now := c.now()
		c.mu.Lock()
		if c.inflight[key] == cl {
			if c.max > 0 && len(c.entries) >= c.max {
				c.sweepLocked(now)
			}
			c.entries[key] = entry[V]{val: cl.val, expiresAt: c.expiry(now), storedAt: now}
		}
		c.mu.Unlock()
	}
	return cl.val, nil
}

// Invalidate removes key from L1. It is the invalidation entry point: the
// transport that delivers invalidation events (outbox/Bus/etc.) belongs to the
// domain, not to this package (ADR-0049 §3).
func (c *Cache[V]) Invalidate(key string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.entries, key)
	delete(c.inflight, key)
	c.mu.Unlock()
	c.recordStats(false, false, true, 0)
}

// InvalidatePrefix removes every live entry whose key begins with prefix and
// returns how many were removed.
//
// It exists because invalidation in practice is scoped to an entity, not a
// single key: "merchant 42's fees changed" must drop that merchant's keys
// regardless of how the caller split them (account, currency, rail, ...).
// Prefix matching is byte-wise against the key produced by [KeyBuilder], so a
// tenant-scoped prefix also scopes the sweep to that tenant.
//
// Cost is O(entries + in-flight loads); call it from the invalidation path, not per request.
func (c *Cache[V]) InvalidatePrefix(prefix string) int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	removed := 0
	for k := range c.inflight {
		if strings.HasPrefix(k, prefix) {
			delete(c.inflight, k)
		}
	}
	for k := range c.entries {
		if strings.HasPrefix(k, prefix) {
			delete(c.entries, k)
			removed++
		}
	}
	c.mu.Unlock()
	if removed > 0 {
		c.recordStats(false, false, true, 0)
	}
	return removed
}

// Len reports the number of live entries.
func (c *Cache[V]) Len() int {
	if c == nil {
		return 0
	}
	n, _, _, _, _ := c.snapshotFull()
	return n
}

// Stats returns an L1 health snapshot.
func (c *Cache[V]) Stats() Stats {
	n, hits, misses, inv, oldest := c.snapshotFull()
	return Stats{
		Entries:        n,
		Hits:           hits,
		Misses:         misses,
		Invalidations:  inv,
		OldestEntryAge: oldest,
	}
}

// sweepLocked removes expired entries; if still at capacity, clears the map.
// Caller must hold c.mu.
func (c *Cache[V]) sweepLocked(now time.Time) {
	for k, e := range c.entries {
		if !e.expiresAt.After(now) {
			delete(c.entries, k)
		}
	}
	if c.max > 0 && len(c.entries) >= c.max {
		clear(c.entries)
	}
}

// recordStats bumps cumulative counters and invokes the optional metric hook.
func (c *Cache[V]) recordStats(hit, miss, invalidate bool, age time.Duration) {
	switch {
	case hit:
		c.counters.addHit()
	case miss:
		c.counters.addMiss()
	case invalidate:
		c.counters.addInvalidation()
	}
	if c.onStats != nil {
		c.onStats(hit, miss, invalidate, age)
	}
}

// snapshotFull reports live entry count, cumulative counters, and the age of
// the oldest live entry.
func (c *Cache[V]) snapshotFull() (entries int, hits, misses, inv int64, oldest time.Duration) {
	if c == nil {
		return 0, 0, 0, 0, 0
	}
	now := c.now()
	c.mu.Lock()
	entries = 0
	for _, e := range c.entries {
		if e.expiresAt.After(now) {
			entries++
			if age := now.Sub(e.storedAt); age > oldest {
				oldest = age
			}
		}
	}
	c.mu.Unlock()
	return entries, c.counters.hits.Load(), c.counters.misses.Load(), c.counters.invalidation.Load(), oldest
}
