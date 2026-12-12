package cache

import "errors"

// Sentinel errors returned by the cache skeleton. L2 backend errors are wrapped
// and surfaced as-is; only L1/Key-level failures use these.
var (
	// ErrNoTenant is returned by [KeyBuilder.Key] when the caller has not opted into a
	// tenant-less key via [KeyBuilder.WithoutTenant] and the context carries no tenant.
	// Refusing rather than silently producing a global key keeps a missing
	// tenant a loud failure instead of a silent cross-tenant read.
	ErrNoTenant = errors.New("cache: no tenant identity in context")

	// ErrInvalidKey reports an ambiguous key component.
	ErrInvalidKey = errors.New("cache: key component contains a reserved separator")

	// ErrNilLoader is returned when [Cache.Get] is called without a loader.
	ErrNilLoader = errors.New("cache: nil loader")

	// ErrBackendUnavailable is returned when an optional L2 backend fails and
	// the cache is configured to fail closed instead of degrading to L1 only.
	ErrBackendUnavailable = errors.New("cache: backend unavailable")
)
