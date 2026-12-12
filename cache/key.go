package cache

import (
	"context"
	"strings"

	"github.com/forgeplex/appkit/callctx"
)

// keySep separates the tenant prefix from the caller-supplied key segments.
// Key rejects a NUL byte inside any component before joining.
const keySep = "\x00"

// KeyBuilder constructs tenant-scoped cache keys. It welds the tenant identity
// taken from the context and checks its presence at runtime (ADR-0049 §2).
//
// A KeyBuilder is safe for concurrent use.
type KeyBuilder struct {
	// allowTenantless permits building keys when the context carries no tenant
	// (system-level cross-tenant work, or a deliberately global key). When
	// false, [KeyBuilder.Key] returns [ErrNoTenant] instead of silently
	// producing a shared key. Domain code must opt in explicitly.
	allowTenantless bool
	// prefix is an optional namespace prepended before the tenant, e.g. the
	// data class ("merchant", "credential"). Empty means no namespace.
	prefix string
}

// NewKeyBuilder returns a KeyBuilder that requires a tenant from the context
// unless [KeyBuilder.WithoutTenant] is used. prefix namespaces the key; pass
// "" for no namespace.
func NewKeyBuilder(prefix string) *KeyBuilder {
	return &KeyBuilder{prefix: prefix}
}

// WithoutTenant returns a copy of b that permits tenant-less keys. Use only for
// system-level cross-tenant reads or deliberately global data; never to work
// around a missing tenant in tenant-scoped business data.
func (b *KeyBuilder) WithoutTenant() *KeyBuilder {
	if b == nil {
		return nil
	}
	clone := *b
	clone.allowTenantless = true
	return &clone
}

// Key builds a cache key from ctx and the given segments.
//
// The tenant identity is taken from callctx. When the context carries no tenant
// and the builder did not opt into [KeyBuilder.WithoutTenant], Key returns
// [ErrNoTenant]: a missing tenant must be a loud failure, not a silent global
// key that reads across tenants.
func (b *KeyBuilder) Key(ctx context.Context, segments ...string) (string, error) {
	if b == nil {
		return "", ErrNoTenant
	}
	tenant := strings.TrimSpace(callctx.From(ctx).TenantID)
	if strings.Contains(b.prefix, keySep) || strings.Contains(tenant, keySep) {
		return "", ErrInvalidKey
	}
	if tenant == "" {
		if !b.allowTenantless {
			return "", ErrNoTenant
		}
	}
	var sb strings.Builder
	if b.prefix != "" {
		sb.WriteString(b.prefix)
		sb.WriteString(keySep)
	}
	if tenant != "" {
		sb.WriteString(tenant)
		sb.WriteString(keySep)
	}
	for i, seg := range segments {
		if strings.Contains(seg, keySep) {
			return "", ErrInvalidKey
		}
		if i > 0 {
			sb.WriteString(keySep)
		}
		sb.WriteString(seg)
	}
	return sb.String(), nil
}
