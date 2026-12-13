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
	k, err := kb.Key("obj-1")
	if err != nil {
		t.Fatalf("Key: %v", err)
	}
	if k != "obj-1" {
		t.Fatalf("key=%q want=%q", k, "obj-1")
	}
	k2, err := kb.Key("obj-1", "detail")
	if err != nil {
		t.Fatalf("Key with sub-segment: %v", err)
	}
	if k2 != "obj-1\x00detail" {
		t.Fatalf("key=%q want=%q", k2, "obj-1\x00detail")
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
	loader := func(_ context.Context, key string) (string, bool, error) { return key, true, nil }

	for _, entry := range [][2]string{
		{"item-1", "summary"},
		{"item-1", "detail"},
		{"item-10", "summary"},
		{"item-2", "summary"},
	} {
		k, err := kb.Key(entry[0], entry[1])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Get(context.Background(), k, loader); err != nil {
			t.Fatal(err)
		}
	}

	// Prefix for "item-1" ends with separator so "item-10" is never evicted.
	pfx, err := kb.Prefix("item-1")
	if err != nil {
		t.Fatal(err)
	}
	if n := c.InvalidatePrefix(pfx); n != 2 {
		t.Fatalf("InvalidatePrefix(%q) removed %d, want 2", pfx, n)
	}
	if c.Len() != 2 {
		t.Fatalf("Len=%d, want 2 (item-10 and item-2 remain)", c.Len())
	}
}

func TestScopedKeyBuilderRejectsInvalidComponents(t *testing.T) {
	t.Parallel()

	var nilBuilder *cache.ScopedKeyBuilder
	if _, err := nilBuilder.Key("obj-1"); !errors.Is(err, cache.ErrInvalidKey) {
		t.Fatalf("nil builder Key err=%v, want ErrInvalidKey", err)
	}
	if _, err := nilBuilder.Prefix("obj-1"); !errors.Is(err, cache.ErrInvalidKey) {
		t.Fatalf("nil builder Prefix err=%v, want ErrInvalidKey", err)
	}

	cases := []struct {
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

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kb := cache.NewScopedKeyBuilder(tc.prefix)
			if _, err := kb.Key(tc.scope, tc.segments...); !errors.Is(err, cache.ErrInvalidKey) {
				t.Fatalf("Key err=%v, want ErrInvalidKey", err)
			}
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
	if want := "catalog\x00global"; kGlobal != want {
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
