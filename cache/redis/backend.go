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
	// failure. loader must be non-nil. The miss-path write-back is fenced:
	// the version marker is captured with the data read, and the loaded
	// value is cached only if the marker still matches — a load spanning a
	// business change never caches its (possibly stale) value. Concurrent
	// misses of the same key each run their own loader call — singleflight
	// across processes is intentionally not provided by this adapter (see
	// ADR-0049 §5).
	Get(ctx context.Context, key string, loader Loader[V]) (V, error)

	// Invalidate removes key. It returns nil on success and a wrapped
	// ErrUnavailable on Redis failure; callers on the write path must not
	// treat that error as a business failure (TTL remains the guarantee).
	Invalidate(ctx context.Context, key string) error

	// InvalidatePrefix removes every indexed key with the given prefix and
	// returns how many indexed keys were swept. Like Invalidate, Redis
	// failure is reported but must not block the business write. Sweeping
	// also bumps each swept key's version marker, fencing in-flight readers
	// from writing back stale values.
	InvalidatePrefix(ctx context.Context, prefix string) (int, error)

	// --- 版本围栏（防回填竞态，ADR-0049 §一致性与 L2 启动）---
	//
	// 版本表示纪律：机制里只有 int64（主模块 cache.Version 是 int64 的**类型
	// 别名**，同型同义——本 module 依赖的已发布 appkit 尚无该别名，签名直接
	// 用 int64，升级依赖后可换写 cache.Version，类型层面完全等价）。域的天然
	// 版本若是时间戳等其他形态，在域边界换算成单调 int64；机制不接受 string。

	// BumpVersion increments and returns key's version marker. The marker
	// survives data invalidation — deleting it together with the data would
	// let in-flight readers pass the write-back comparison against an empty
	// marker (fence defeated). Markers live 1:1 with entity keys touched by
	// the write path and are NOT TTL'd: a vanished marker reads as 0, which
	// only ever fails closed (a reader that captured 0 while the marker is
	// gone is indistinguishable from "never written" — and the data TTL
	// bounds the damage either way).
	BumpVersion(ctx context.Context, key string) (int64, error)

	// BumpAndInvalidate atomically bumps key's version marker and deletes
	// its cached data (single Lua script). Preferred over Invalidate on the
	// write path: the bump fences in-flight readers from writing back values
	// loaded before the business change committed.
	BumpAndInvalidate(ctx context.Context, key string) (int64, error)

	// SetIfVersion writes v under key only if key's version marker still
	// equals captured (the value the reader snapshotted before its
	// authoritative load); a changed marker means a write happened during
	// the read and the loaded value may be stale — the write is skipped and
	// false is returned. This is the conditional write-back primitive
	// (ADR-0049); Get wires it automatically on the miss path.
	SetIfVersion(ctx context.Context, key string, captured int64, v V) (bool, error)
}

// Loader is the miss-recovery function: same type as the L1 mechanism
// (github.com/forgeplex/appkit/cache.Loader) so a domain wires one loader
// shape across both levels. ok=false means "do not cache".
type Loader[V any] = cache.Loader[V]
