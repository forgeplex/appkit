package cache_test

import (
	"context"
	"testing"

	"github.com/forgeplex/appkit/cache"
)

// A tenantless key must never alias a tenant key. Without a marker,
// tenantless ["tenantA","key"] would produce the same string as tenant
// "tenantA" with ["key"].
func TestTenantlessKeyNeverAliasesTenantKey(t *testing.T) {
	t.Parallel()
	tenantless := cache.NewKeyBuilder("merchant").WithoutTenant()
	tenantKey := cache.NewKeyBuilder("merchant")

	kTenantless, err := tenantless.Key(context.Background(), "tenantA", "key")
	if err != nil {
		t.Fatal(err)
	}
	kTenant, err := tenantKey.Key(tenantCtx("tenantA"), "key")
	if err != nil {
		t.Fatal(err)
	}
	if kTenantless == kTenant {
		t.Fatalf("tenantless and tenant keys collide: %q == %q", kTenantless, kTenant)
	}

	// Cross-check the bare case too: tenantless ["tenantA"] vs tenant "tenantA" with no segments.
	kTenantlessBare, err := tenantless.Key(context.Background(), "tenantA")
	if err != nil {
		t.Fatal(err)
	}
	kTenantBare, err := tenantKey.Key(tenantCtx("tenantA"))
	if err != nil {
		t.Fatal(err)
	}
	if kTenantlessBare == kTenantBare {
		t.Fatalf("tenantless and tenant keys collide: %q == %q", kTenantlessBare, kTenantBare)
	}

	// Tenantless keys with distinct segment sequences must still differ.
	kA, err := tenantless.Key(context.Background(), "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	kB, err := tenantless.Key(context.Background(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if kA == kB {
		t.Fatalf("distinct tenantless keys collide: %q == %q", kA, kB)
	}
}
