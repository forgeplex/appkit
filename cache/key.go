package cache

import (
	"context"
	"fmt"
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

// ScopedKeyBuilder constructs tenant-independent cache keys scoped to explicit
// object identifiers. Unlike [KeyBuilder], it never reads callctx.TenantID and
// requires at least one non-empty scope segment plus non-empty sub-segments.
//
// A ScopedKeyBuilder is safe for concurrent use.
type ScopedKeyBuilder struct {
	prefix string
}

// NewScopedKeyBuilder returns a ScopedKeyBuilder for non-tenant object-scoped
// keys. prefix is an optional namespace prepended before the scope segment;
// pass "" for no namespace.
func NewScopedKeyBuilder(prefix string) *ScopedKeyBuilder {
	return &ScopedKeyBuilder{prefix: prefix}
}

// Key builds a cache key from an explicit non-empty scope segment and optional
// non-empty sub-segments. It never inspects context or callctx.TenantID.
//
// Empty, whitespace-only, or NUL-containing segments return an error matching
// [ErrInvalidKey].
func (b *ScopedKeyBuilder) Key(scope string, segments ...string) (string, error) {
	return b.build(scope, segments, false)
}

// Prefix builds a key prefix ending with the internal segment separator for
// [Cache.InvalidatePrefix]. Ending with the separator prevents boundary
// collisions between adjacent scopes (for example "item-1" and "item-10").
//
// Validation rules match [ScopedKeyBuilder.Key].
func (b *ScopedKeyBuilder) Prefix(scope string, segments ...string) (string, error) {
	return b.build(scope, segments, true)
}

func (b *ScopedKeyBuilder) build(scope string, segments []string, trailingSep bool) (string, error) {
	if b == nil {
		return "", fmt.Errorf("%w: nil key builder", ErrInvalidKey)
	}
	if strings.Contains(b.prefix, keySep) {
		return "", ErrInvalidKey
	}
	if b.prefix != "" && strings.TrimSpace(b.prefix) == "" {
		return "", fmt.Errorf("%w: blank prefix", ErrInvalidKey)
	}
	if strings.Contains(scope, keySep) {
		return "", ErrInvalidKey
	}
	if strings.TrimSpace(scope) == "" {
		return "", fmt.Errorf("%w: empty scope segment", ErrInvalidKey)
	}
	for _, seg := range segments {
		if strings.Contains(seg, keySep) {
			return "", ErrInvalidKey
		}
		if strings.TrimSpace(seg) == "" {
			return "", fmt.Errorf("%w: empty key segment", ErrInvalidKey)
		}
	}
	var sb strings.Builder
	if b.prefix != "" {
		sb.WriteString(b.prefix)
		sb.WriteString(keySep)
	}
	sb.WriteString(scope)
	for _, seg := range segments {
		sb.WriteString(keySep)
		sb.WriteString(seg)
	}
	if trailingSep {
		sb.WriteString(keySep)
	}
	return sb.String(), nil
}
