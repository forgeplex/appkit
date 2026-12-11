package redis

import (
	"context"
	"errors"

	"github.com/forgeplex/appkit/cache"
)

// Sentinel errors surface backend conditions callers must distinguish.
var (
	// ErrNilClient is returned by constructors when the Redis client is nil.
	// A nil client is a wiring error: fail loudly at construction instead of
	// degrading silently at request time.
	ErrNilClient = errors.New("redis: client is nil")

	// ErrUnavailable wraps Redis communication failures on the write path
	// (invalidation). Read-path failures are not errors: they degrade to
	// misses so the caller falls through to its loader (fail-open, ADR-0049).
	ErrUnavailable = errors.New("redis: backend unavailable")
)

// Serializer converts values to and from the bytes stored in Redis. The
// default is encoding/json; provide your own when the value type has a
// faster or stricter wire format. Marshal errors abort the write; Unmarshal
// errors degrade the read to a miss (a corrupt or schema-drifted entry must
// never surface as a backend failure).
type Serializer[V any] interface {
	Marshal(v V) ([]byte, error)
	Unmarshal(data []byte) (V, error)
}

// Store is the shared L2 cache exposed to data-owner code. It is safe for
// concurrent use. Semantics mirror appkit/cache.Cache's L1 contract where
// they overlap (Get/Invalidate), with two L2-specific additions:
//
//   - Prefix invalidation scans by key prefix (no keyspace scanning — the
//     index of record keys is maintained by the store itself).
//   - Get falls back to the supplied loader on miss and on any Redis error
//     (fail-open); a loader returning ok=false is not cached.
type Store[V any] interface {
	// Get returns the cached value, loading it via loader on miss or Redis
	// failure. loader must be non-nil. Concurrent misses of the same key
	// each run their own loader call — singleflight across processes is
	// intentionally not provided by this adapter (see ADR-0049 §5).
	Get(ctx context.Context, key string, loader Loader[V]) (V, error)

	// Invalidate removes key. It returns nil on success and a wrapped
	// ErrUnavailable on Redis failure; callers on the write path must not
	// treat that error as a business failure (TTL remains the guarantee).
	Invalidate(ctx context.Context, key string) error

	// InvalidatePrefix removes every indexed key with the given prefix and
	// returns how many entries were removed from the index. Like Invalidate,
	// Redis failure is reported but must not block the business write.
	InvalidatePrefix(ctx context.Context, prefix string) (int, error)
}

// Loader is the miss-recovery function: same type as the L1 mechanism
// (github.com/forgeplex/appkit/cache.Loader) so a domain wires one loader
// shape across both levels. ok=false means "do not cache".
type Loader[V any] = cache.Loader[V]
