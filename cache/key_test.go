package cache_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit/cache"
)

func TestScopedKeyBuilderIsolatesObjectsAndIgnoresTenantContext(t *testing.T) {
	t.Parallel()
	kb := cache.NewScopedKeyBuilder("catalog")

	k1, err := kb.Key("obj-a", "region-us", "v1")
	if err != nil {
		t.Fatalf("Key obj-a: %v", err)
	}
	k2, err := kb.Key("obj-b", "region-us", "v1")
	if err != nil {
		t.Fatalf("Key obj-b: %v", err)
	}
	if k1 == k2 {
		t.Fatalf("distinct objects must not collide: %q == %q", k1, k2)
	}
	if want := "catalog\x00obj-a\x00region-us\x00v1"; k1 != want {
		t.Fatalf("key=%q want=%q", k1, want)
	}

	// Cache entries keyed via ScopedKeyBuilder stay stable even when the request
	// context carries different or residual callctx TenantID values.
	c := cache.New(cache.Config[string]{TTL: time.Minute})
	var loads atomic.Int64
	loader := func(_ context.Context, key string) (string, bool, error) {
		loads.Add(1)
		return "val:" + key, true, nil
	}

	for _, ctx := range []context.Context{
		context.Background(),
		tenantCtx("residual-a"),
		tenantCtx("residual-b"),
	} {
		key, err := kb.Key("obj-a", "region-us", "v1")
		if err != nil {
			t.Fatal(err)
		}
		v, err := c.Get(ctx, key, loader)
		if err != nil {
			t.Fatal(err)
		}
		if v != "val:"+k1 {
			t.Fatalf("got %q want %q", v, "val:"+k1)
		}
	}
	if loads.Load() != 1 {
		t.Fatalf("residual TenantID must not split cache entries: loads=%d want=1", loads.Load())
	}

	// Second object loads independently.
	v2, err := c.Get(tenantCtx("residual-a"), k2, loader)
	if err != nil {
		t.Fatal(err)
	}
	if v2 != "val:"+k2 || loads.Load() != 2 {
		t.Fatalf("second object must isolate from first: v=%q loads=%d", v2, loads.Load())
	}
}

func TestScopedKeyBuilderWithoutPrefix(t *testing.T) {
	t.Parallel()
	kb := cache.NewScopedKeyBuilder("")
	k1, err := kb.Key("obj-1", "summary")
	if err != nil {
		t.Fatalf("Key: %v", err)
	}
	if k1 != "obj-1\x00summary" {
		t.Fatalf("key=%q want=%q", k1, "obj-1\x00summary")
	}
	k2, err := kb.Key("obj-1", "detail", "v1")
	if err != nil {
		t.Fatalf("Key with extra sub-segment: %v", err)
	}
	if k2 != "obj-1\x00detail\x00v1" {
		t.Fatalf("key=%q want=%q", k2, "obj-1\x00detail\x00v1")
	}
	pfx, err := kb.Prefix("obj-1")
	if err != nil {
		t.Fatalf("Prefix: %v", err)
	}
	if pfx != "obj-1\x00" {
		t.Fatalf("prefix=%q want=%q", pfx, "obj-1\x00")
	}
}

func TestScopedKeyBuilderPrefixInvalidationBoundary(t *testing.T) {
	t.Parallel()
	kb := cache.NewScopedKeyBuilder("records")
	c := cache.New(cache.Config[string]{TTL: time.Hour})
	var loads atomic.Int64
	loader := func(_ context.Context, key string) (string, bool, error) {
		loads.Add(1)
		return "v:" + key, true, nil
	}

	// Populate multiple keys under "scope" (including single-subsegment and
	// multi-subsegment keys) alongside adjacent scopes "scope2" and "scope-10".
	entries := [][]string{
		{"scope", "root"},
		{"scope", "detail"},
		{"scope", "nested", "a"},
		{"scope", "nested", "b"},
		{"scope", "nested2", "a"},
		{"scope2", "root"},
		{"scope-10", "detail"},
	}
	keys := make([]string, 0, len(entries))
	for _, entry := range entries {
		k, err := kb.Key(entry[0], entry[1], entry[2:]...)
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, k)
		if _, err := c.Get(context.Background(), k, loader); err != nil {
			t.Fatal(err)
		}
	}
	if c.Len() != len(entries) || loads.Load() != int64(len(entries)) {
		t.Fatalf("initial Len=%d loads=%d want=%d", c.Len(), loads.Load(), len(entries))
	}

	// Sub-prefix invalidates only keys under ("scope", "nested", ...), leaving
	// ("scope", "nested2", "a") and sibling keys under "scope" intact.
	subPfx, err := kb.Prefix("scope", "nested")
	if err != nil {
		t.Fatal(err)
	}
	if n := c.InvalidatePrefix(subPfx); n != 2 {
		t.Fatalf("InvalidatePrefix(%q) removed %d, want 2", subPfx, n)
	}
	if c.Len() != 5 {
		t.Fatalf("Len after sub-prefix=%d, want 5", c.Len())
	}

	// Scope-level Prefix("scope") invalidates every remaining key in "scope"
	// while leaving adjacent scopes ("scope2", "scope-10") untouched.
	pfx, err := kb.Prefix("scope")
	if err != nil {
		t.Fatal(err)
	}
	if n := c.InvalidatePrefix(pfx); n != 3 {
		t.Fatalf("InvalidatePrefix(%q) removed %d, want 3", pfx, n)
	}
	if c.Len() != 2 {
		t.Fatalf("Len=%d, want 2 (scope2 and scope-10 remain)", c.Len())
	}

	// Adjacent scopes remain cached without triggering loader.
	beforeLoads := loads.Load()
	for _, adjKey := range keys[5:] {
		got, err := c.Get(context.Background(), adjKey, loader)
		if err != nil {
			t.Fatal(err)
		}
		if got != "v:"+adjKey {
			t.Fatalf("adjacent key %q got %q want %q", adjKey, got, "v:"+adjKey)
		}
	}
	if loads.Load() != beforeLoads {
		t.Fatalf("adjacent scopes were unexpectedly evicted: loads=%d want=%d", loads.Load(), beforeLoads)
	}

	// Evicted keys under "scope" reload on next Get.
	if _, err := c.Get(context.Background(), keys[0], loader); err != nil {
		t.Fatal(err)
	}
	if loads.Load() != beforeLoads+1 {
		t.Fatalf("evicted key did not reload: loads=%d want=%d", loads.Load(), beforeLoads+1)
	}
}

func TestScopedKeyBuilderRejectsInvalidComponents(t *testing.T) {
	t.Parallel()

	var nilBuilder *cache.ScopedKeyBuilder
	if _, err := nilBuilder.Key("obj-1", "detail"); !errors.Is(err, cache.ErrInvalidKey) {
		t.Fatalf("nil builder Key err=%v, want ErrInvalidKey", err)
	}
	if _, err := nilBuilder.Prefix("obj-1"); !errors.Is(err, cache.ErrInvalidKey) {
		t.Fatalf("nil builder Prefix err=%v, want ErrInvalidKey", err)
	}

	keyCases := []struct {
		name     string
		prefix   string
		scope    string
		key      string
		segments []string
	}{
		{name: "empty scope", prefix: "catalog", scope: "", key: "detail"},
		{name: "whitespace scope", prefix: "catalog", scope: "   \t\n", key: "detail"},
		{name: "empty required key segment", prefix: "catalog", scope: "obj-1", key: ""},
		{name: "whitespace required key segment", prefix: "catalog", scope: "obj-1", key: "  \t\n"},
		{name: "nul in required key segment", prefix: "catalog", scope: "obj-1", key: "a\x00b"},
		{name: "empty trailing segment", prefix: "catalog", scope: "obj-1", key: "detail", segments: []string{""}},
		{name: "whitespace segment", prefix: "catalog", scope: "obj-1", key: "detail", segments: []string{"a", "  "}},
		{name: "empty middle segment", prefix: "catalog", scope: "obj-1", key: "detail", segments: []string{"a", "", "b"}},
		{name: "nul in prefix", prefix: "bad\x00ns", scope: "obj-1", key: "detail"},
		{name: "blank non-empty prefix", prefix: "   ", scope: "obj-1", key: "detail"},
		{name: "nul in scope", prefix: "catalog", scope: "obj\x001", key: "detail"},
		{name: "nul in trailing segment", prefix: "catalog", scope: "obj-1", key: "detail", segments: []string{"a\x00b"}},
	}

	for _, tc := range keyCases {
		t.Run("Key/"+tc.name, func(t *testing.T) {
			kb := cache.NewScopedKeyBuilder(tc.prefix)
			if _, err := kb.Key(tc.scope, tc.key, tc.segments...); !errors.Is(err, cache.ErrInvalidKey) {
				t.Fatalf("Key err=%v, want ErrInvalidKey", err)
			}
		})
	}

	prefixCases := []struct {
		name     string
		prefix   string
		scope    string
		segments []string
	}{
		{name: "empty scope", prefix: "catalog", scope: ""},
		{name: "whitespace scope", prefix: "catalog", scope: "   \t\n"},
		{name: "empty trailing segment", prefix: "catalog", scope: "obj-1", segments: []string{""}},
		{name: "whitespace segment", prefix: "catalog", scope: "obj-1", segments: []string{"a", "  "}},
		{name: "empty middle segment", prefix: "catalog", scope: "obj-1", segments: []string{"a", "", "b"}},
		{name: "nul in prefix", prefix: "bad\x00ns", scope: "obj-1", segments: []string{"a"}},
		{name: "blank non-empty prefix", prefix: "   ", scope: "obj-1", segments: []string{"a"}},
		{name: "nul in scope", prefix: "catalog", scope: "obj\x001", segments: []string{"a"}},
		{name: "nul in segment", prefix: "catalog", scope: "obj-1", segments: []string{"a\x00b"}},
	}

	for _, tc := range prefixCases {
		t.Run("Prefix/"+tc.name, func(t *testing.T) {
			kb := cache.NewScopedKeyBuilder(tc.prefix)
			if _, err := kb.Prefix(tc.scope, tc.segments...); !errors.Is(err, cache.ErrInvalidKey) {
				t.Fatalf("Prefix err=%v, want ErrInvalidKey", err)
			}
		})
	}
}

func TestWithoutTenantRemainsBackwardCompatible(t *testing.T) {
	t.Parallel()
	kb := cache.NewKeyBuilder("catalog").WithoutTenant()

	kGlobal, err := kb.Key(context.Background(), "global")
	if err != nil {
		t.Fatalf("WithoutTenant without context tenant: %v", err)
	}
	if want := "catalog\x00\x00global"; kGlobal != want {
		t.Fatalf("key=%q want=%q", kGlobal, want)
	}

	// Preserve existing WithoutTenant behavior when context carries a tenant.
	kWithTenant, err := kb.Key(tenantCtx("t1"), "global")
	if err != nil {
		t.Fatalf("WithoutTenant with context tenant: %v", err)
	}
	if want := "catalog\x00t1\x00global"; kWithTenant != want {
		t.Fatalf("key=%q want=%q", kWithTenant, want)
	}
}
