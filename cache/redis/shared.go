package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Lua 脚本：围栏的原子性落在 Redis 侧单脚本内，避免读-改-写竞态。

// getDataVerScript 单次往返取数据与版本标记（命中路径不亏：与原来一样 1 RTT）。
// KEYS[1]=数据键 KEYS[2]=版本标记。返回 {数据或 null, 标记或 "0"}。
const getDataVerScript = `
local d = redis.call('GET', KEYS[1])
local v = redis.call('GET', KEYS[2])
return {d, v or '0'}
`

// casWriteScript 条件写回：标记与捕获值一致才写。标记消失（过期/被删）按 0 计，
// 与捕获值不符即放弃——围栏失败方向是「不缓存」，宁可多一次回源。
// KEYS[1]=数据键 KEYS[2]=版本标记 KEYS[3]=索引集
// ARGV[1]=原始值 ARGV[2]=数据 TTL 毫秒 ARGV[3]=捕获版本 ARGV[4]=索引成员 ARGV[5]=索引 TTL 毫秒
const casWriteScript = `
local cur = redis.call('GET', KEYS[2])
local curn = 0
if cur then curn = tonumber(cur) end
if curn ~= tonumber(ARGV[3]) then return 0 end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
redis.call('SADD', KEYS[3], ARGV[4])
redis.call('PEXPIRE', KEYS[3], ARGV[5])
return 1
`

// bumpScript 写路径原子对：INCR 版本标记 + DEL 数据键。标记存活于数据失效
// （ADR-0049：标记随数据一起删会让围栏形同虚设）。
// KEYS[1]=版本标记 KEYS[2]=数据键。返回新标记值。
const bumpScript = `
local v = redis.call('INCR', KEYS[1])
redis.call('DEL', KEYS[2])
return v
`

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

	// IndexKeyPrefix is the Redis key prefix holding the per-key index sets
	// that enable prefix invalidation without Redis KEYS/SCAN.
	// Defaults to "appkit:cache:idx:".
	IndexKeyPrefix string

	// DataKeyPrefix namespaces data keys. Defaults to "appkit:cache:v1:".
	// Bump it (v1→v2) when the wire format changes incompatibly.
	DataKeyPrefix string

	// VersionKeyPrefix namespaces the version markers used by the write-back
	// fence (ADR-0049 §一致性与 L2 启动). Defaults to "appkit:cache:v1:ver:".
	// Markers are NOT TTL'd and survive data invalidation; they live 1:1
	// with entity keys touched by the write path.
	VersionKeyPrefix string
}

// store is the shared-anchor Store implementation.
type store[V any] struct {
	rdb     *redis.Client
	ttl     time.Duration
	ser     Serializer[V]
	idxPfx  string
	dataPfx string
	verPfx  string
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
	verPfx := cfg.VersionKeyPrefix
	if verPfx == "" {
		verPfx = "appkit:cache:v1:ver:"
	}
	return &store[V]{rdb: rdb, ttl: cfg.TTL, ser: ser, idxPfx: idxPfx, dataPfx: dataPfx, verPfx: verPfx}
}

// jsonSerializer adapts encoding/json to Serializer[V].
type jsonSerializer[V any] struct{}

func (jsonSerializer[V]) Marshal(v V) ([]byte, error) { return json.Marshal(v) }
func (jsonSerializer[V]) Unmarshal(data []byte) (V, error) {
	var v V
	err := json.Unmarshal(data, &v)
	return v, err
}

// Key namespacing.
func (s *store[V]) dataKey(key string) string    { return s.dataPfx + key }
func (s *store[V]) indexKey(key string) string   { return s.idxPfx + key }
func (s *store[V]) versionKey(key string) string { return s.verPfx + key }

// Get implements Store.Get with fail-open degradation and automatic
// write-back fencing: the version marker is captured together with the data
// read (single round trip), and the miss-path write-back is conditional on
// that captured version (SetIfVersion). A reader whose load spanned a
// business change therefore never caches the stale value it may have read.
func (s *store[V]) Get(ctx context.Context, key string, loader Loader[V]) (V, error) {
	var zero V
	if loader == nil {
		return zero, errors.New("redis: loader is nil")
	}
	res, err := s.rdb.Eval(ctx, getDataVerScript, []string{s.dataKey(key), s.versionKey(key)}).Result()
	if err != nil {
		// Redis 故障：fail-open——无法捕获版本，降级为不带围栏的尽力写入
		//（SetIfVersion 在 Redis 恢复前也会失败，值照常返回，正确性不依赖缓存）。
		return s.load(ctx, key, 0, loader)
	}
	arr, ok := res.([]interface{})
	if !ok || len(arr) != 2 {
		// 防御：脚本返回形态异常按 miss 处理（fail-open）。
		return s.load(ctx, key, 0, loader)
	}
	if arr[0] != nil {
		raw, convErr := toBytes(arr[0])
		if convErr == nil {
			if v, uerr := s.ser.Unmarshal(raw); uerr == nil {
				return v, nil
			}
			// 损坏/漂移条目：丢弃并按 miss 走（fail-open），带着已捕获的版本。
			_, _ = s.rdb.Del(ctx, s.dataKey(key)).Result()
		}
	}
	captured := parseVersion(arr[1])
	return s.load(ctx, key, captured, loader)
}

// load 运行 loader 并做围栏写回：仅当版本标记仍等于捕获值才缓存。
// 写回失败（围栏拒绝或 Redis 故障）不影响返回值——值已在手，下次读再 miss。
func (s *store[V]) load(ctx context.Context, key string, captured int64, loader Loader[V]) (V, error) {
	v, ok, err := loader(ctx, key)
	if err != nil || !ok {
		return v, err
	}
	_, _ = s.SetIfVersion(ctx, key, captured, v) // best-effort，见上
	return v, nil
}

// BumpVersion implements Store.BumpVersion.
func (s *store[V]) BumpVersion(ctx context.Context, key string) (int64, error) {
	n, err := s.rdb.Incr(ctx, s.versionKey(key)).Result()
	if err != nil {
		return 0, fmt.Errorf("%w: bump version %q: %v", ErrUnavailable, key, err)
	}
	return n, nil
}

// BumpAndInvalidate implements Store.BumpAndInvalidate（原子：INCR 标记 + DEL 数据）。
func (s *store[V]) BumpAndInvalidate(ctx context.Context, key string) (int64, error) {
	res, err := s.rdb.Eval(ctx, bumpScript, []string{s.versionKey(key), s.dataKey(key)}).Result()
	if err != nil {
		return 0, fmt.Errorf("%w: bump+invalidate %q: %v", ErrUnavailable, key, err)
	}
	n, ok := res.(int64)
	if !ok {
		return 0, fmt.Errorf("%w: bump+invalidate %q: unexpected script result %T", ErrUnavailable, key, res)
	}
	return n, nil
}

// SetIfVersion implements Store.SetIfVersion（Lua 原子条件写回 + 索引维护）。
func (s *store[V]) SetIfVersion(ctx context.Context, key string, captured int64, v V) (bool, error) {
	raw, err := s.ser.Marshal(v)
	if err != nil {
		return false, fmt.Errorf("redis: marshal: %w", err)
	}
	indexTtlMs := s.ttl.Milliseconds() * 2 // 索引存活期 > 数据存活期（清扫永远找得到活数据）
	res, err := s.rdb.Eval(ctx, casWriteScript,
		[]string{s.dataKey(key), s.versionKey(key), s.indexKey(key)},
		raw, s.ttl.Milliseconds(), captured, key, indexTtlMs).Result()
	if err != nil {
		return false, fmt.Errorf("%w: conditional write %q: %v", ErrUnavailable, key, err)
	}
	n, ok := res.(int64)
	if !ok {
		return false, fmt.Errorf("%w: conditional write %q: unexpected script result %T", ErrUnavailable, key, res)
	}
	return n == 1, nil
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
// Each swept key is bump+deleted atomically (bumpScript), fencing in-flight
// readers exactly like the single-key write path.
//
// Two documented contracts:
//
//   - prefix is used as a Redis glob pattern component: glob metacharacters
//     ("*", "?", "[") in prefix change the match semantics. Callers pass
//     data-key prefixes (typically produced by cache.KeyBuilder), which do
//     not contain them; validating user-supplied input is the caller's job.
//   - a Get that repopulates a key between sweep collection and the per-key
//     bump leaves its new value deleted (harmless — it repopulates on next
//     read) while the bump still fences any reader that snapshotted before
//     the sweep. Neither breaks correctness.
func (s *store[V]) InvalidatePrefix(ctx context.Context, prefix string) (int, error) {
	// Collect member keys from every index set whose name starts with prefix.
	var members []string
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
			setMembers, merr := s.rdb.SMembers(ctx, idx).Result()
			if merr != nil && !errors.Is(merr, redis.Nil) {
				return 0, fmt.Errorf("%w: index %q: %v", ErrUnavailable, idx, merr)
			}
			members = append(members, setMembers...)
		}
		if cursor == 0 {
			break
		}
	}
	if len(members) == 0 {
		return 0, nil
	}
	// 每个成员原子 bump+DEL（非事务 pipeline：逐键原子即够，清扫无需跨键事务）。
	pipe := s.rdb.Pipeline()
	for _, k := range members {
		pipe.Eval(ctx, bumpScript, []string{s.versionKey(k), s.dataKey(k)})
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, fmt.Errorf("%w: prefix %q sweep: %v", ErrUnavailable, prefix, err)
	}
	// Drop the collected index sets; a stale index only causes no-op bumps.
	for _, idx := range indexSets {
		_, _ = s.rdb.Del(ctx, idx).Result()
	}
	return len(members), nil
}

// toBytes 把 Lua 返回的字符串/字节形态统一为 []byte。
func toBytes(v interface{}) ([]byte, error) {
	switch t := v.(type) {
	case string:
		return []byte(t), nil
	case []byte:
		return t, nil
	default:
		return nil, fmt.Errorf("redis: unexpected bulk value type %T", v)
	}
}

// parseVersion 把脚本返回的标记字符串解析为 int64；异常形态按 0 计
// （0 与「无标记」同义，围栏失败方向是不缓存，见 casWriteScript 注释）。
func parseVersion(v interface{}) int64 {
	s, ok := v.(string)
	if !ok {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
