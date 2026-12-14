// Package ratelimit provides an atomic distributed token-bucket rate limiter
// driven by Redis TIME (via Lua) with zero third-party dependencies.
//
// Any Redis client can plug in by implementing the 2-method ScriptRunner
// interface. Example adapter for github.com/redis/go-redis/v9 (automatically
// using EVALSHA with NOSCRIPT fallback):
//
//	type redisRunner struct {
//		rdb    *redis.Client
//		script *redis.Script
//	}
//	func newRedisRunner(rdb *redis.Client) *redisRunner {
//		return &redisRunner{rdb: rdb, script: redis.NewScript(ratelimit.TokenBucketScript)}
//	}
//	func (r *redisRunner) EvalScript(ctx context.Context, _ string, keys []string, args ...any) (any, error) {
//		return r.script.Run(ctx, r.rdb, keys, args...).Result()
//	}
//	func (r *redisRunner) Del(ctx context.Context, keys ...string) error {
//		return r.rdb.Del(ctx, keys...).Err()
//	}
//
// For unit tests and single-instance local development without Redis, use
// NewMemoryLimiter or NewMemoryRunner.
package ratelimit

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
)

// Dimension identifies the rate-limiting scope used for key construction and
// telemetry labels.
type Dimension string

const (
	DimIP      Dimension = "ip"
	DimAccount Dimension = "account"
	DimClient  Dimension = "client"
	DimGlobal  Dimension = "global"
)

// Rule defines a token bucket: Capacity is the burst limit and Window is the
// duration required to refill a completely empty bucket back to Capacity.
// For example, Capacity=20 and Window=time.Minute allows a sustained rate of
// 20 requests/minute with bursts up to 20.
type Rule struct {
	Capacity int
	Window   time.Duration
}

// Result describes the outcome of one rate-limit check.
type Result struct {
	Allowed    bool
	Remaining  int
	RetryAfter time.Duration
}

// RetryAfterSeconds converts RetryAfter to an HTTP Retry-After header value in
// whole seconds, rounding up and never returning less than 1.
func (r Result) RetryAfterSeconds() int {
	if r.RetryAfter <= 0 {
		return 1
	}
	s := int(math.Ceil(r.RetryAfter.Seconds()))
	if s < 1 {
		return 1
	}
	return s
}

// ScriptRunner abstracts the minimal Redis commands needed by Limiter so
// appkit does not depend on any specific Redis driver.
type ScriptRunner interface {
	// EvalScript evaluates script with keys and args and returns the Redis
	// array reply (typically []any of int64, or []int64).
	EvalScript(ctx context.Context, script string, keys []string, args ...any) (any, error)
	// Del removes one or more keys.
	Del(ctx context.Context, keys ...string) error
}

// TokenBucketScript is the atomic Redis Lua token-bucket script.
//
// It reads Redis TIME rather than caller clocks so clock skew across multiple
// application instances cannot distort refill rates or inflate quotas.
//
// KEYS[1]: bucket key (see Key)
// ARGV[1]: capacity (positive integer)
// ARGV[2]: window in milliseconds (positive integer)
// ARGV[3]: cost (positive integer)
//
// Returns {allowed (0|1), floor(remaining_tokens), retry_after_ms}.
const TokenBucketScript = `
local key        = KEYS[1]
local capacity   = tonumber(ARGV[1])
local window_ms  = tonumber(ARGV[2])
local cost       = tonumber(ARGV[3])

local t      = redis.call('TIME')
local now_ms = t[1] * 1000 + math.floor(t[2] / 1000)

local refill_per_ms = capacity / window_ms

local bucket = redis.call('HMGET', key, 'tokens', 'ts')
local tokens = tonumber(bucket[1])
local ts     = tonumber(bucket[2])

if tokens == nil or ts == nil then
  tokens = capacity
  ts     = now_ms
end

local elapsed = now_ms - ts
if elapsed < 0 then elapsed = 0 end
tokens = math.min(capacity, tokens + elapsed * refill_per_ms)

local allowed        = 0
local retry_after_ms = 0

if tokens >= cost then
  tokens  = tokens - cost
  allowed = 1
else
  retry_after_ms = math.ceil((cost - tokens) / refill_per_ms)
end

redis.call('HSET', key, 'tokens', tokens, 'ts', now_ms)
redis.call('PEXPIRE', key, window_ms * 2)

return {allowed, math.floor(tokens), retry_after_ms}
`

// Limiter evaluates token-bucket rate limits via a ScriptRunner.
type Limiter struct {
	runner  ScriptRunner
	enabled bool
}

// New constructs a Limiter. When enabled is false, Allow/AllowN always allow
// and Reset is a no-op without touching runner (runner may be nil).
func New(runner ScriptRunner, enabled bool) *Limiter {
	return &Limiter{runner: runner, enabled: enabled}
}

// NewMemoryLimiter constructs an enabled Limiter backed by an in-memory
// MemoryRunner, suitable for unit tests and single-instance local development.
func NewMemoryLimiter() *Limiter {
	return New(NewMemoryRunner(), true)
}

// Key constructs the Redis key for a (dimension, identity) bucket using the
// stable "rl:" prefix for operational inspection and cleanup.
func Key(dim Dimension, identity string) string {
	return fmt.Sprintf("rl:%s:%s", dim, identity)
}

// Allow consumes one token from the (dim, identity) bucket.
func (l *Limiter) Allow(ctx context.Context, dim Dimension, identity string, rule Rule) (Result, error) {
	return l.AllowN(ctx, dim, identity, rule, 1)
}

// AllowN consumes n tokens from the (dim, identity) bucket.
//
// Invalid rules (Capacity <= 0 or Window < 1ms) or non-positive costs are
// rejected with Allowed=false and a non-nil error.
//
// Backend failures (ScriptRunner errors or malformed replies) fail open
// (Allowed=true with a non-nil error) so a Redis outage does not take down
// authentication or core endpoints while still surfacing the error for logging
// and alerting.
func (l *Limiter) AllowN(
	ctx context.Context, dim Dimension, identity string, rule Rule, n int,
) (Result, error) {
	if l == nil || !l.enabled {
		return Result{Allowed: true, Remaining: rule.Capacity}, nil
	}
	windowMS := rule.Window.Milliseconds()
	if rule.Capacity <= 0 || windowMS <= 0 {
		return Result{}, fmt.Errorf("ratelimit: invalid rule: capacity=%d window=%s", rule.Capacity, rule.Window)
	}
	if n <= 0 {
		return Result{}, fmt.Errorf("ratelimit: invalid cost: %d", n)
	}
	if l.runner == nil {
		return Result{Allowed: true, Remaining: 0}, errors.New("ratelimit: script runner is nil")
	}

	key := Key(dim, identity)
	raw, err := l.runner.EvalScript(ctx, TokenBucketScript, []string{key}, rule.Capacity, windowMS, n)
	if err != nil {
		// Fail open on backend errors; callers log/alert on err.
		return Result{Allowed: true, Remaining: 0}, fmt.Errorf("ratelimit: eval script: %w", err)
	}

	res, err := parseScriptResult(raw)
	if err != nil {
		return Result{Allowed: true, Remaining: 0}, err
	}
	return res, nil
}

// Reset deletes the bucket for (dim, identity), restoring full capacity.
func (l *Limiter) Reset(ctx context.Context, dim Dimension, identity string) error {
	if l == nil || !l.enabled {
		return nil
	}
	if l.runner == nil {
		return errors.New("ratelimit: script runner is nil")
	}
	if err := l.runner.Del(ctx, Key(dim, identity)); err != nil {
		return fmt.Errorf("ratelimit: reset bucket: %w", err)
	}
	return nil
}

func parseScriptResult(raw any) (Result, error) {
	var vals [3]int64
	switch s := raw.(type) {
	case []any:
		if len(s) != 3 {
			return Result{}, fmt.Errorf("ratelimit: unexpected script reply length %d", len(s))
		}
		for i, elem := range s {
			v, ok := toInt64(elem)
			if !ok {
				return Result{}, fmt.Errorf("ratelimit: unexpected script reply element[%d] type %T", i, elem)
			}
			vals[i] = v
		}
	case []int64:
		if len(s) != 3 {
			return Result{}, fmt.Errorf("ratelimit: unexpected script reply length %d", len(s))
		}
		copy(vals[:], s)
	default:
		return Result{}, fmt.Errorf("ratelimit: unexpected script reply type %T", raw)
	}

	return Result{
		Allowed:    vals[0] == 1,
		Remaining:  int(vals[1]),
		RetryAfter: time.Duration(vals[2]) * time.Millisecond,
	}, nil
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int64(n), true
	default:
		return 0, false
	}
}

type memBucket struct {
	tokens      float64
	tsMS        int64
	expiresAtMS int64
}

const (
	defaultMaxMemoryBuckets = 65536
	memorySweepInterval     = 1024
)

// MemoryRunner is a concurrency-safe in-memory ScriptRunner implementing the
// exact same token-bucket algorithm and expiration semantics as
// TokenBucketScript. Intended for unit tests and local development without Redis.
type MemoryRunner struct {
	mu         sync.Mutex
	buckets    map[string]memBucket
	now        func() time.Time
	maxBuckets int
	ops        uint64
}

// NewMemoryRunner creates a MemoryRunner using time.Now.
func NewMemoryRunner() *MemoryRunner {
	return NewMemoryRunnerWithClock(time.Now)
}

// NewMemoryRunnerWithClock creates a MemoryRunner using a caller-supplied clock
// for deterministic testing.
func NewMemoryRunnerWithClock(now func() time.Time) *MemoryRunner {
	if now == nil {
		now = time.Now
	}
	return &MemoryRunner{
		buckets:    make(map[string]memBucket),
		now:        now,
		maxBuckets: defaultMaxMemoryBuckets,
	}
}

// EvalScript executes the token-bucket algorithm in memory and returns a
// []any{int64(allowed), int64(remaining), int64(retryAfterMS)} slice matching
// Redis Lua's wire reply shape.
func (m *MemoryRunner) EvalScript(ctx context.Context, _ string, keys []string, args ...any) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(keys) != 1 || len(args) != 3 {
		return nil, fmt.Errorf("ratelimit: memory runner expected 1 key and 3 args, got %d keys and %d args", len(keys), len(args))
	}
	capacity, ok1 := toInt64(args[0])
	windowMS, ok2 := toInt64(args[1])
	cost, ok3 := toInt64(args[2])
	if !ok1 || !ok2 || !ok3 || capacity <= 0 || windowMS <= 0 || cost <= 0 {
		return nil, errors.New("ratelimit: memory runner received invalid arguments")
	}

	key := keys[0]
	nowMS := m.now().UnixMilli()
	refillPerMS := float64(capacity) / float64(windowMS)

	m.mu.Lock()
	defer m.mu.Unlock()

	m.ops++
	if m.ops%memorySweepInterval == 0 {
		m.sweepExpiredLocked(nowMS)
	}

	b, ok := m.buckets[key]
	if !ok && m.maxBuckets > 0 && len(m.buckets) >= m.maxBuckets {
		m.sweepExpiredLocked(nowMS)
		if len(m.buckets) >= m.maxBuckets {
			m.evictOldestLocked()
		}
	}
	var tokens float64
	if !ok || nowMS >= b.expiresAtMS {
		tokens = float64(capacity)
	} else {
		elapsed := nowMS - b.tsMS
		if elapsed < 0 {
			elapsed = 0
		}
		tokens = math.Min(float64(capacity), b.tokens+float64(elapsed)*refillPerMS)
	}

	var allowed int64
	var retryMS int64
	if tokens >= float64(cost) {
		tokens -= float64(cost)
		allowed = 1
	} else {
		retryMS = int64(math.Ceil((float64(cost) - tokens) / refillPerMS))
	}

	m.buckets[key] = memBucket{
		tokens:      tokens,
		tsMS:        nowMS,
		expiresAtMS: nowMS + windowMS*2,
	}
	return []any{allowed, int64(math.Floor(tokens)), retryMS}, nil
}

func (m *MemoryRunner) sweepExpiredLocked(nowMS int64) {
	for k, b := range m.buckets {
		if nowMS >= b.expiresAtMS {
			delete(m.buckets, k)
		}
	}
}

func (m *MemoryRunner) evictOldestLocked() {
	var oldestKey string
	var oldestExp int64
	first := true
	for k, b := range m.buckets {
		if first || b.expiresAtMS < oldestExp {
			oldestKey = k
			oldestExp = b.expiresAtMS
			first = false
		}
	}
	if !first {
		delete(m.buckets, oldestKey)
	}
}

// Del removes the specified keys from the in-memory store.
func (m *MemoryRunner) Del(ctx context.Context, keys ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range keys {
		delete(m.buckets, k)
	}
	return nil
}

var _ ScriptRunner = (*MemoryRunner)(nil)
