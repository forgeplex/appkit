package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Config configures a Store.
type Config[V any] struct {
	// TTL is the lifetime of cached entries. Must be > 0: Redis-side expiry
	// is the staleness floor that backstops invalidation (ADR-0049 二次修订:
	// TTL 是保底，失效是快路径). No default is invented.
	TTL time.Duration

	// Serializer converts values to stored bytes. Nil selects the default
	// encoding/json implementation (wired by New; not exported as a type —
	// provide your own Serializer[V] implementation for other wire formats).
	Serializer Serializer[V]

	// IndexKeyPrefix is the Redis key prefix holding the set of live data
	// keys per data-key prefix, enabling prefix invalidation without
	// Redis KEYS/SCAN. Defaults to "appkit:cache:idx:".
	IndexKeyPrefix string

	// DataKeyPrefix namespaces data keys. Defaults to "appkit:cache:v1:".
	// Bump it (v1→v2) when the wire format changes incompatibly.
	DataKeyPrefix string
}

// store is the shared-anchor Store implementation.
type store[V any] struct {
	rdb     *redis.Client
	ttl     time.Duration
	ser     Serializer[V]
	idxPfx  string
	dataPfx string
}

// New builds a Store backed by rdb. It panics on nil client or TTL <= 0:
// wiring errors fail loudly at construction, never silently at request time.
func New[V any](rdb *redis.Client, cfg Config[V]) Store[V] {
	if rdb == nil {
		panic(ErrNilClient.Error())
	}
	if cfg.TTL <= 0 {
		panic("redis: TTL must be > 0 (TTL is the staleness floor, ADR-0049)")
	}
	ser := cfg.Serializer
	if ser == nil {
		ser = jsonSerializer[V]{}
	}
	idxPfx := cfg.IndexKeyPrefix
	if idxPfx == "" {
		idxPfx = "appkit:cache:idx:"
	}
	dataPfx := cfg.DataKeyPrefix
	if dataPfx == "" {
		dataPfx = "appkit:cache:v1:"
	}
	return &store[V]{rdb: rdb, ttl: cfg.TTL, ser: ser, idxPfx: idxPfx, dataPfx: dataPfx}
}

// jsonSerializer adapts encoding/json to Serializer[V].
type jsonSerializer[V any] struct{}

func (jsonSerializer[V]) Marshal(v V) ([]byte, error) { return json.Marshal(v) }
func (jsonSerializer[V]) Unmarshal(data []byte) (V, error) {
	var v V
	err := json.Unmarshal(data, &v)
	return v, err
}

// dataKey namespaces a logical key for Redis.
func (s *store[V]) dataKey(key string) string { return s.dataPfx + key }

// indexKey is the Redis set key recording live data keys under a prefix.
func (s *store[V]) indexKey(prefix string) string { return s.idxPfx + prefix }

// Get implements Store.Get with fail-open degradation.
func (s *store[V]) Get(ctx context.Context, key string, loader Loader[V]) (V, error) {
	var zero V
	if loader == nil {
		return zero, errors.New("redis: loader is nil")
	}
	raw, err := s.rdb.Get(ctx, s.dataKey(key)).Bytes()
	switch {
	case err == nil:
		v, uerr := s.ser.Unmarshal(raw)
		if uerr == nil {
			return v, nil
		}
		// Corrupt/schema-drifted entry: treat as miss (fail-open) and drop
		// the bad entry so it stops poisoning this key. Fall through to the
		// loader rather than returning the zero value.
		_, _ = s.rdb.Del(ctx, s.dataKey(key)).Result()
	case errors.Is(err, redis.Nil):
		// Genuine miss: fall through to loader.
	default:
		// Redis failure: fail-open — degrade to miss. Correctness must not
		// depend on Redis availability (ADR-049).
		return s.load(ctx, key, loader)
	}
	return s.load(ctx, key, loader)
}

// load runs the loader and caches the result best-effort.
func (s *store[V]) load(ctx context.Context, key string, loader Loader[V]) (V, error) {
	v, ok, err := loader(ctx, key)
	if err != nil || !ok {
		return v, err
	}
	// Best-effort write: a failed cache write must not fail the request —
	// the value is already in hand; the next read simply misses again.
	// Index bookkeeping is best-effort too: a missing index entry only
	// weakens future prefix invalidation (TTL still bounds staleness).
	_ = s.setBestEffort(ctx, key, v)
	return v, nil
}

// setBestEffort writes the entry and indexes it under its prefix.
func (s *store[V]) setBestEffort(ctx context.Context, key string, v V) error {
	raw, err := s.ser.Marshal(v)
	if err != nil {
		return fmt.Errorf("redis: marshal: %w", err)
	}
	dk := s.dataKey(key)
	idx := s.indexKey(key)
	pipe := s.rdb.TxPipeline()
	pipe.Set(ctx, dk, raw, s.ttl)
	// Index the key under its own full key as the index set name; prefix
	// invalidation reads the union of indexes whose name starts with the
	// requested prefix. Index TTL outlives data TTL so the bookkeeping does
	// not vanish before the entries it describes.
	pipe.SAdd(ctx, idx, key)
	pipe.Expire(ctx, idx, s.ttl*2)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("redis: write: %w", err)
	}
	return nil
}

// Invalidate implements Store.Invalidate.
func (s *store[V]) Invalidate(ctx context.Context, key string) error {
	if _, err := s.rdb.Del(ctx, s.dataKey(key)).Result(); err != nil {
		return fmt.Errorf("%w: invalidate %q: %v", ErrUnavailable, key, err)
	}
	return nil
}

// InvalidatePrefix implements Store.InvalidatePrefix. Index bookkeeping
// uses one Redis set per indexed key (named after the key itself under
// IndexKeyPrefix); a prefix sweep collects the sets whose names start with
// the requested prefix. Collection uses SCAN (bounded per call, no blocking
// KEYS) because the number of distinct keys can be large; this runs on the
// invalidation path, not per request.
//
// Two documented contracts:
//
//   - prefix is used as a Redis glob pattern component: glob metacharacters
//     ("*", "?", "[") in prefix change the match semantics. Callers pass
//     data-key prefixes (typically produced by cache.KeyBuilder), which do
//     not contain them; validating user-supplied input is the caller's job.
//   - a Get that repopulates a key between the data-key deletion and the
//     index-set deletion leaves its index entry behind: the next sweep
//     deletes a live key early (harmless — it repopulates on next read) or
//     misses one (TTL still bounds staleness). Neither breaks correctness.
func (s *store[V]) InvalidatePrefix(ctx context.Context, prefix string) (int, error) {
	// Collect member keys from every index set whose name starts with prefix.
	var dataKeys []string
	var indexSets []string
	var cursor uint64
	for {
		var batch []string
		var err error
		batch, cursor, err = s.rdb.Scan(ctx, cursor, s.idxPfx+prefix+"*", 100).Result()
		if err != nil {
			return 0, fmt.Errorf("%w: scan index %q: %v", ErrUnavailable, prefix, err)
		}
		for _, idx := range batch {
			indexSets = append(indexSets, idx)
			members, merr := s.rdb.SMembers(ctx, idx).Result()
			if merr != nil && !errors.Is(merr, redis.Nil) {
				return 0, fmt.Errorf("%w: index %q: %v", ErrUnavailable, idx, merr)
			}
			dataKeys = append(dataKeys, members...)
		}
		if cursor == 0 {
			break
		}
	}
	if len(dataKeys) == 0 {
		return 0, nil
	}
	removed, err := s.rdb.Del(ctx, toDataKeys(s.dataPfx, dataKeys)...).Result()
	if err != nil {
		return 0, fmt.Errorf("%w: prefix %q: %v", ErrUnavailable, prefix, err)
	}
	// Drop the collected index sets; a stale index only causes no-op deletes.
	for _, idx := range indexSets {
		_, _ = s.rdb.Del(ctx, idx).Result()
	}
	return int(removed), nil
}

// toDataKeys maps logical keys to their Redis data key names.
func toDataKeys(dataPfx string, keys []string) []string {
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = dataPfx + k
	}
	return out
}
