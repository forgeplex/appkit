package cache_test

import (
	"context"
	"errors"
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
	if want := "merchant" + "\x00" + "global"; k != want {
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
