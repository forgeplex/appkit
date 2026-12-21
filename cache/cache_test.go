package cache_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit/cache"
	"github.com/forgeplex/appkit/callctx"
)

// fakeClock is a manually advanced clock for deterministic TTL tests.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(1_700_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func tenantCtx(tenantID string) context.Context {
	return callctx.With(context.Background(), callctx.Meta{TenantID: tenantID})
}

func TestGetCachesAndExpires(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	c := cache.New(cache.Config[string]{TTL: 10 * time.Second, Now: clk.Now})

	var loads atomic.Int64
	loader := func(_ context.Context, key string) (string, bool, error) {
		loads.Add(1)
		return "value-for-" + key, true, nil
	}

	ctx := tenantCtx("t1")
	v, err := c.Get(ctx, "k", loader)
	if err != nil {
		t.Fatal(err)
	}
	if v != "value-for-k" {
		t.Fatalf("got %q", v)
	}
	if loads.Load() != 1 {
		t.Fatalf("loads = %d, want 1", loads.Load())
	}

	// Second get within TTL: served from cache, no extra load.
	v, _ = c.Get(ctx, "k", loader)
	if v != "value-for-k" || loads.Load() != 1 {
		t.Fatalf("cache hit failed: v=%q loads=%d", v, loads.Load())
	}

	// Advance past TTL: next get reloads.
	clk.Advance(11 * time.Second)
	v, _ = c.Get(ctx, "k", loader)
	if v != "value-for-k" || loads.Load() != 2 {
		t.Fatalf("expiry reload failed: v=%q loads=%d", v, loads.Load())
	}

	st := c.Stats()
	if st.Hits != 1 || st.Misses != 2 {
		t.Fatalf("stats hits=%d misses=%d, want 1/2", st.Hits, st.Misses)
	}
}

func TestLoaderNotFoundNotCached(t *testing.T) {
	t.Parallel()
	c := cache.New(cache.Config[string]{TTL: time.Minute})
	var loads atomic.Int64
	loader := func(_ context.Context, _ string) (string, bool, error) {
		loads.Add(1)
		return "", false, nil
	}
	ctx := tenantCtx("t1")
	for range 3 {
		if _, err := c.Get(ctx, "missing", loader); err != nil {
			t.Fatal(err)
		}
	}
	if loads.Load() != 3 {
		t.Fatalf("not-found must not be cached: loads=%d", loads.Load())
	}
	if c.Len() != 0 {
		t.Fatalf("Len=%d, want 0", c.Len())
	}
}

func TestSingleflightConcurrentLoadOnce(t *testing.T) {
	t.Parallel()
	c := cache.New(cache.Config[string]{TTL: time.Minute})
	var loads atomic.Int64
	release := make(chan struct{})
	loader := func(_ context.Context, key string) (string, bool, error) {
		loads.Add(1)
		<-release // hold all concurrent loads until released
		return "v-" + key, true, nil
	}
	ctx := tenantCtx("t1")

	const n = 20
	var wg sync.WaitGroup
	results := make([]string, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			v, err := c.Get(ctx, "hot", loader)
			if err != nil {
				t.Errorf("goroutine %d: %v", i, err)
				return
			}
			results[i] = v
		}(i)
	}
	// Give loaders a moment to all pile up, then release.
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	if loads.Load() != 1 {
		t.Fatalf("singleflight failed: loads=%d, want 1", loads.Load())
	}
	for i, r := range results {
		if r != "v-hot" {
			t.Fatalf("result[%d]=%q", i, r)
		}
	}
}

func TestKeyWeldsTenant(t *testing.T) {
	t.Parallel()
	kb := cache.NewKeyBuilder("merchant")

	k1, err := kb.Key(tenantCtx("tenantA"), "acct", "123")
	if err != nil {
		t.Fatal(err)
	}
	k2, err := kb.Key(tenantCtx("tenantB"), "acct", "123")
	if err != nil {
		t.Fatal(err)
	}
	if k1 == k2 {
		t.Fatalf("tenant must change key: %q == %q", k1, k2)
	}
	if want := "merchant" + "\x00" + "tenantA" + "\x00" + "acct" + "\x00" + "123"; k1 != want {
		t.Fatalf("key=%q want=%q", k1, want)
	}
}

func TestKeyNoTenantFailsUnlessOptIn(t *testing.T) {
	t.Parallel()
	kb := cache.NewKeyBuilder("merchant")

	// No tenant, no opt-in: must fail loudly, not produce a global key.
	if _, err := kb.Key(context.Background(), "acct"); !errors.Is(err, cache.ErrNoTenant) {
		t.Fatalf("err=%v, want ErrNoTenant", err)
	}

	// Opt-in tenantless: allowed.
	k, err := kb.WithoutTenant().Key(context.Background(), "global")
	if err != nil {
		t.Fatalf("opt-in tenantless key failed: %v", err)
	}
	if want := "merchant" + "\x00" + "\x00" + "global"; k != want {
		t.Fatalf("key=%q want=%q", k, want)
	}
}

func TestInvalidateForcesReload(t *testing.T) {
	t.Parallel()
	c := cache.New(cache.Config[string]{TTL: time.Hour})
	var loads atomic.Int64
	loader := func(_ context.Context, key string) (string, bool, error) {
		loads.Add(1)
		return "v" + key, true, nil
	}
	ctx := tenantCtx("t1")

	c.Get(ctx, "k", loader)
	c.Get(ctx, "k", loader) // hit
	if loads.Load() != 1 {
		t.Fatalf("loads=%d after hit, want 1", loads.Load())
	}

	c.Invalidate("k")
	c.Get(ctx, "k", loader) // must reload
	if loads.Load() != 2 {
		t.Fatalf("loads=%d after invalidate, want 2", loads.Load())
	}
	if c.Stats().Invalidations != 1 {
		t.Fatalf("invalidations=%d, want 1", c.Stats().Invalidations)
	}
}

func TestMaxEntriesSweep(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	c := cache.New(cache.Config[string]{TTL: time.Minute, MaxEntries: 3, Now: clk.Now})
	ctx := tenantCtx("t1")
	loader := func(_ context.Context, key string) (string, bool, error) {
		return key, true, nil
	}
	for _, k := range []string{"a", "b", "c", "d"} {
		if _, err := c.Get(ctx, k, loader); err != nil {
			t.Fatal(err)
		}
	}
	// Capacity 3 exceeded: coarse sweep must keep the map bounded.
	if c.Len() > 3 {
		t.Fatalf("Len=%d exceeds max 3", c.Len())
	}
}

func TestStatsOldestEntryAge(t *testing.T) {
	t.Parallel()
	clk := newFakeClock()
	c := cache.New(cache.Config[string]{TTL: time.Hour, Now: clk.Now})
	ctx := tenantCtx("t1")
	loader := func(_ context.Context, key string) (string, bool, error) { return key, true, nil }

	c.Get(ctx, "old", loader)
	clk.Advance(30 * time.Second)
	c.Get(ctx, "new", loader)

	st := c.Stats()
	if st.Entries != 2 {
		t.Fatalf("entries=%d, want 2", st.Entries)
	}
	if st.OldestEntryAge != 30*time.Second {
		t.Fatalf("oldest age=%v, want 30s", st.OldestEntryAge)
	}
}

func TestNewPanicsOnNonPositiveTTL(t *testing.T) {
	t.Parallel()
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic for TTL <= 0")
		}
	}()
	cache.New(cache.Config[string]{TTL: 0})
}

func TestNilLoaderAndNilCache(t *testing.T) {
	t.Parallel()
	c := cache.New(cache.Config[string]{TTL: time.Minute})
	if _, err := c.Get(tenantCtx("t"), "k", nil); !errors.Is(err, cache.ErrNilLoader) {
		t.Fatalf("nil loader err=%v", err)
	}
	var nilCache *cache.Cache[string]
	if _, err := nilCache.Get(tenantCtx("t"), "k", func(context.Context, string) (string, bool, error) { return "", true, nil }); !errors.Is(err, cache.ErrNilLoader) {
		t.Fatalf("nil cache err=%v", err)
	}
	// Nil cache must not panic on Invalidate/Len.
	nilCache.Invalidate("k")
	if nilCache.Len() != 0 {
		t.Fatal("nil cache Len != 0")
	}
}

func TestStatsHookInvoked(t *testing.T) {
	t.Parallel()
	var hits, misses, inv atomic.Int64
	c := cache.New(cache.Config[string]{
		TTL: time.Minute,
		OnStats: func(hit, miss, invalidate bool, _ time.Duration) {
			switch {
			case hit:
				hits.Add(1)
			case miss:
				misses.Add(1)
			case invalidate:
				inv.Add(1)
			}
		},
	})
	ctx := tenantCtx("t1")
	loader := func(_ context.Context, key string) (string, bool, error) { return key, true, nil }

	c.Get(ctx, "k", loader) // miss
	c.Get(ctx, "k", loader) // hit
	c.Invalidate("k")       // invalidate

	if hits.Load() != 1 || misses.Load() != 1 || inv.Load() != 1 {
		t.Fatalf("hook hits=%d misses=%d inv=%d, want 1/1/1", hits.Load(), misses.Load(), inv.Load())
	}
}

func TestJitterSpreadsExpiry(t *testing.T) {
	t.Parallel()
	// Jitter must move expiry off the exact TTL boundary so a burst of stores
	// does not expire in lockstep.
	base := time.Unix(1_700_000_000, 0)
	clk := &fakeClock{now: base}
	c := cache.New(cache.Config[string]{TTL: 10 * time.Second, Jitter: time.Second, Now: clk.Now})

	loader := func(_ context.Context, key string) (string, bool, error) { return key, true, nil }
	ctx := tenantCtx("t1")

	// Store several keys at distinct instants inside the jitter window.
	for i := range 5 {
		clk.Advance(200 * time.Millisecond)
		if _, err := c.Get(ctx, fmt.Sprintf("k%d", i), loader); err != nil {
			t.Fatal(err)
		}
	}
	if c.Len() != 5 {
		t.Fatalf("Len=%d, want 5", c.Len())
	}

	// Advance just past TTL without jitter: with spread expiries not all
	// entries may be gone yet, and some may already be. The invariant we care
	// about is that expiry is not a single instant: at TTL-epsilon at least one
	// entry survives.
	clk2 := &fakeClock{now: base}
	c2 := cache.New(cache.Config[string]{TTL: 10 * time.Second, Jitter: 2 * time.Second, Now: clk2.Now})
	for i := range 8 {
		clk2.Advance(100 * time.Millisecond)
		if _, err := c2.Get(ctx, fmt.Sprintf("j%d", i), loader); err != nil {
			t.Fatal(err)
		}
	}
	// 8.7s in: with ±2s spread the earliest-stored entry (TTL-Jitter = 8s) has
	// expired while later ones (up to TTL+Jitter = 12s) are still live, so a
	// reload returns the fresh marker only for the expired ones.
	clk2.Advance(8700 * time.Millisecond)
	refreshed := 0
	for i := range 8 {
		v, err := c2.Get(ctx, fmt.Sprintf("j%d", i), func(_ context.Context, key string) (string, bool, error) {
			return "reload:" + key, true, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(v, "reload:") {
			refreshed++
		}
	}
	if refreshed == 8 || refreshed == 0 {
		t.Fatalf("expiry should be spread, not uniform: %d of 8 expired at 8.7s", refreshed)
	}
}

func TestJitterValidation(t *testing.T) {
	t.Parallel()
	t.Run("negative", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic for negative Jitter")
			}
		}()
		cache.New(cache.Config[string]{TTL: time.Second, Jitter: -time.Second})
	})
	t.Run("not-less-than-ttl", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected panic for Jitter >= TTL")
			}
		}()
		cache.New(cache.Config[string]{TTL: time.Second, Jitter: time.Second})
	})
}

func TestInvalidatePrefix(t *testing.T) {
	t.Parallel()
	c := cache.New(cache.Config[string]{TTL: time.Hour})
	ctx := tenantCtx("t1")
	loader := func(_ context.Context, key string) (string, bool, error) { return key, true, nil }

	// Tenant-scoped keys, several shapes per merchant.
	for _, k := range []string{"m1:acct", "m1:fee:usd", "m1:fee:brl", "m2:acct", "m2:fee:usd"} {
		if _, err := c.Get(ctx, k, loader); err != nil {
			t.Fatal(err)
		}
	}
	if c.Len() != 5 {
		t.Fatalf("Len=%d, want 5", c.Len())
	}

	n := c.InvalidatePrefix("m1")
	if n != 3 {
		t.Fatalf("InvalidatePrefix removed %d, want 3", n)
	}
	if c.Len() != 2 {
		t.Fatalf("Len=%d, want 2 (only m2 remains)", c.Len())
	}

	// A prefix that matches nothing removes nothing and does not count as an
	// invalidation.
	if n := c.InvalidatePrefix("nope"); n != 0 {
		t.Fatalf("empty prefix sweep removed %d", n)
	}
	if got := c.Stats().Invalidations; got != 1 {
		t.Fatalf("Invalidations=%d, want 1", got)
	}

	// Nil cache must not panic.
	var nilCache *cache.Cache[string]
	if n := nilCache.InvalidatePrefix("x"); n != 0 {
		t.Fatalf("nil cache InvalidatePrefix=%d", n)
	}
}

func TestInvalidatePrefixIsTenantScoped(t *testing.T) {
	t.Parallel()
	kb := cache.NewKeyBuilder("fee")
	c := cache.New(cache.Config[string]{TTL: time.Hour})
	loader := func(_ context.Context, key string) (string, bool, error) { return key, true, nil }

	for _, tenant := range []string{"t1", "t2"} {
		for _, seg := range []string{"acct", "usd"} {
			k, err := kb.Key(tenantCtx(tenant), seg)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Get(context.Background(), k, loader); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Sweeping with a tenant-scoped prefix (prefix + tenant separator) drops
	// only that tenant's keys — the KeyBuilder's weld is what makes this
	// possible without the domain hand-rolling prefixes.
	tenantPrefix := "fee" + "\x00" + "t1" + "\x00"
	if n := c.InvalidatePrefix(tenantPrefix); n != 2 {
		t.Fatalf("tenant sweep removed %d, want 2", n)
	}
	if c.Len() != 2 {
		t.Fatalf("Len=%d, want 2", c.Len())
	}
}

func TestStatsHitRatio(t *testing.T) {
	t.Parallel()
	c := cache.New(cache.Config[string]{TTL: time.Hour})
	ctx := tenantCtx("t1")
	loader := func(_ context.Context, key string) (string, bool, error) { return key, true, nil }

	if got := c.Stats().HitRatio(); got != 0 {
		t.Fatalf("HitRatio on empty = %v, want 0", got)
	}

	c.Get(ctx, "k", loader) // miss
	c.Get(ctx, "k", loader) // hit
	c.Get(ctx, "k", loader) // hit
	if got := c.Stats().HitRatio(); got != 2.0/3.0 {
		t.Fatalf("HitRatio=%v, want 2/3", got)
	}
}
