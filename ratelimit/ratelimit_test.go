package ratelimit_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit/ratelimit"
)

const (
	testCapacity = 5
	testWindow   = time.Minute
)

var testRule = ratelimit.Rule{Capacity: testCapacity, Window: testWindow}

func TestAllowExhaustsCapacity(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	l := ratelimit.New(ratelimit.NewMemoryRunnerWithClock(func() time.Time { return now }), true)

	for i := range testCapacity {
		res, err := l.Allow(t.Context(), ratelimit.DimIP, "1.2.3.4", testRule)
		if err != nil {
			t.Fatalf("attempt %d error: %v", i+1, err)
		}
		if !res.Allowed {
			t.Fatalf("attempt %d denied, want allowed (capacity %d)", i+1, testCapacity)
		}
		if want := testCapacity - i - 1; res.Remaining != want {
			t.Errorf("attempt %d remaining = %d, want %d", i+1, res.Remaining, want)
		}
	}

	res, err := l.Allow(t.Context(), ratelimit.DimIP, "1.2.3.4", testRule)
	if err != nil {
		t.Fatalf("over-limit error: %v", err)
	}
	if res.Allowed {
		t.Fatalf("attempt %d allowed, want denied", testCapacity+1)
	}
	if res.RetryAfter <= 0 {
		t.Errorf("RetryAfter = %v, want > 0", res.RetryAfter)
	}
	if got := res.RetryAfterSeconds(); got < 1 {
		t.Errorf("RetryAfterSeconds() = %d, want >= 1", got)
	}
}

func TestBucketsAreIsolated(t *testing.T) {
	t.Parallel()
	l := ratelimit.NewMemoryLimiter()

	drain := func(dim ratelimit.Dimension, identity string) {
		t.Helper()
		for range testCapacity {
			if _, err := l.Allow(t.Context(), dim, identity, testRule); err != nil {
				t.Fatalf("drain %s/%s: %v", dim, identity, err)
			}
		}
	}

	t.Run("same dimension different identity", func(t *testing.T) {
		drain(ratelimit.DimAccount, "alice@example.com")
		res, err := l.Allow(t.Context(), ratelimit.DimAccount, "bob@example.com", testRule)
		if err != nil {
			t.Fatalf("Allow bob: %v", err)
		}
		if !res.Allowed {
			t.Error("other account must not be affected")
		}
	})

	t.Run("same identity different dimension", func(t *testing.T) {
		const identity = "shared"
		drain(ratelimit.DimIP, identity)
		res, err := l.Allow(t.Context(), ratelimit.DimClient, identity, testRule)
		if err != nil {
			t.Fatalf("Allow client: %v", err)
		}
		if !res.Allowed {
			t.Error("same identity on different dimension must not share a bucket")
		}
	})
}

func TestAllowNChargesMultipleTokens(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	l := ratelimit.New(ratelimit.NewMemoryRunnerWithClock(func() time.Time { return now }), true)

	res, err := l.AllowN(t.Context(), ratelimit.DimAccount, "carol@example.com", testRule, testCapacity)
	if err != nil {
		t.Fatalf("AllowN: %v", err)
	}
	if !res.Allowed || res.Remaining != 0 {
		t.Fatalf("AllowN full capacity = %+v, want allowed=true remaining=0", res)
	}

	res, err = l.Allow(t.Context(), ratelimit.DimAccount, "carol@example.com", testRule)
	if err != nil {
		t.Fatalf("Allow after drain: %v", err)
	}
	if res.Allowed {
		t.Error("expected denial when bucket is empty")
	}
}

func TestTokensRefillOverTime(t *testing.T) {
	t.Parallel()

	t.Run("deterministic clock", func(t *testing.T) {
		now := time.Unix(1_700_000_000, 0)
		l := ratelimit.New(ratelimit.NewMemoryRunnerWithClock(func() time.Time { return now }), true)
		fast := ratelimit.Rule{Capacity: 2, Window: 100 * time.Millisecond}

		for range fast.Capacity {
			if res, err := l.Allow(t.Context(), ratelimit.DimIP, "5.6.7.8", fast); err != nil || !res.Allowed {
				t.Fatalf("initial Allow = %+v, %v", res, err)
			}
		}
		res, err := l.Allow(t.Context(), ratelimit.DimIP, "5.6.7.8", fast)
		if err != nil || res.Allowed {
			t.Fatalf("empty bucket Allow = %+v, %v", res, err)
		}
		if res.RetryAfter != 50*time.Millisecond {
			t.Errorf("RetryAfter = %v, want 50ms", res.RetryAfter)
		}

		// Advance half window -> 1 token refilled.
		now = now.Add(50 * time.Millisecond)
		res, err = l.Allow(t.Context(), ratelimit.DimIP, "5.6.7.8", fast)
		if err != nil || !res.Allowed || res.Remaining != 0 {
			t.Fatalf("after half window = %+v, %v", res, err)
		}

		// Advance past 2x window -> bucket expires and resets to full capacity.
		now = now.Add(250 * time.Millisecond)
		res, err = l.Allow(t.Context(), ratelimit.DimIP, "5.6.7.8", fast)
		if err != nil || !res.Allowed || res.Remaining != 1 {
			t.Fatalf("after expiration = %+v, %v", res, err)
		}
	})

	t.Run("wall clock", func(t *testing.T) {
		l := ratelimit.NewMemoryLimiter()
		fast := ratelimit.Rule{Capacity: 2, Window: 80 * time.Millisecond}
		for range fast.Capacity {
			if _, err := l.Allow(t.Context(), ratelimit.DimIP, "8.8.4.4", fast); err != nil {
				t.Fatal(err)
			}
		}
		if res, _ := l.Allow(t.Context(), ratelimit.DimIP, "8.8.4.4", fast); res.Allowed {
			t.Fatal("bucket should be empty")
		}
		time.Sleep(fast.Window + 20*time.Millisecond)
		res, err := l.Allow(t.Context(), ratelimit.DimIP, "8.8.4.4", fast)
		if err != nil || !res.Allowed {
			t.Fatalf("after window refill = %+v, %v", res, err)
		}
	})
}

func TestResetClearsBucket(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	l := ratelimit.New(ratelimit.NewMemoryRunnerWithClock(func() time.Time { return now }), true)

	for range testCapacity {
		if _, err := l.Allow(t.Context(), ratelimit.DimAccount, "dave@example.com", testRule); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Reset(t.Context(), ratelimit.DimAccount, "dave@example.com"); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	res, err := l.Allow(t.Context(), ratelimit.DimAccount, "dave@example.com", testRule)
	if err != nil {
		t.Fatalf("Allow after reset: %v", err)
	}
	if !res.Allowed || res.Remaining != testCapacity-1 {
		t.Errorf("after Reset = %+v, want allowed=true remaining=%d", res, testCapacity-1)
	}
}

func TestDisabledLimiterAlwaysAllows(t *testing.T) {
	t.Parallel()
	l := ratelimit.New(nil, false)

	for i := range testCapacity * 3 {
		res, err := l.Allow(t.Context(), ratelimit.DimIP, "9.9.9.9", testRule)
		if err != nil {
			t.Fatalf("attempt %d error: %v", i+1, err)
		}
		if !res.Allowed {
			t.Fatalf("disabled limiter denied attempt %d", i+1)
		}
	}
	if err := l.Reset(t.Context(), ratelimit.DimIP, "9.9.9.9"); err != nil {
		t.Errorf("disabled Reset error: %v", err)
	}
}

func TestInvalidRuleAndCostAreRejected(t *testing.T) {
	t.Parallel()
	l := ratelimit.NewMemoryLimiter()

	badRules := map[string]ratelimit.Rule{
		"zero capacity":     {Capacity: 0, Window: testWindow},
		"negative capacity": {Capacity: -1, Window: testWindow},
		"zero window":       {Capacity: testCapacity, Window: 0},
		"negative window":   {Capacity: testCapacity, Window: -time.Second},
		"sub-millisecond":   {Capacity: testCapacity, Window: 500 * time.Microsecond},
	}
	for name, bad := range badRules {
		t.Run(name, func(t *testing.T) {
			res, err := l.Allow(t.Context(), ratelimit.DimIP, "1.1.1.1", bad)
			if err == nil {
				t.Fatalf("expected error for %s, got %+v", name, res)
			}
			if res.Allowed {
				t.Errorf("invalid rule %s must not allow", name)
			}
		})
	}

	for _, cost := range []int{0, -1, -100} {
		res, err := l.AllowN(t.Context(), ratelimit.DimIP, "1.1.1.1", testRule, cost)
		if err == nil || res.Allowed {
			t.Errorf("AllowN(cost=%d) = %+v, %v; want error and Allowed=false", cost, res, err)
		}
	}
}

type stubRunner struct {
	evalFn func(ctx context.Context, script string, keys []string, args ...any) (any, error)
	delFn  func(ctx context.Context, keys ...string) error
}

func (s *stubRunner) EvalScript(ctx context.Context, script string, keys []string, args ...any) (any, error) {
	return s.evalFn(ctx, script, keys, args...)
}

func (s *stubRunner) Del(ctx context.Context, keys ...string) error {
	return s.delFn(ctx, keys...)
}

func TestScriptRunnerContractAndFailOpen(t *testing.T) {
	t.Parallel()

	t.Run("passes exact script, key, and args", func(t *testing.T) {
		var gotScript string
		var gotKeys []string
		var gotArgs []any
		var deleted []string

		l := ratelimit.New(&stubRunner{
			evalFn: func(_ context.Context, script string, keys []string, args ...any) (any, error) {
				gotScript = script
				gotKeys = keys
				gotArgs = args
				return []int64{1, 4, 0}, nil
			},
			delFn: func(_ context.Context, keys ...string) error {
				deleted = append(deleted, keys...)
				return nil
			},
		}, true)

		res, err := l.AllowN(t.Context(), ratelimit.DimAccount, "user-42", ratelimit.Rule{Capacity: 10, Window: 30 * time.Second}, 2)
		if err != nil {
			t.Fatalf("AllowN: %v", err)
		}
		if !res.Allowed || res.Remaining != 4 || res.RetryAfter != 0 {
			t.Fatalf("unexpected result: %+v", res)
		}
		if gotScript != ratelimit.TokenBucketScript {
			t.Error("EvalScript did not receive TokenBucketScript")
		}
		if len(gotKeys) != 1 || gotKeys[0] != "rl:account:user-42" {
			t.Errorf("keys = %v, want [rl:account:user-42]", gotKeys)
		}
		if len(gotArgs) != 3 || gotArgs[0] != 10 || gotArgs[1] != int64(30_000) || gotArgs[2] != 2 {
			t.Errorf("args = %#v, want [10, 30000, 2]", gotArgs)
		}

		if err := l.Reset(t.Context(), ratelimit.DimAccount, "user-42"); err != nil {
			t.Fatalf("Reset: %v", err)
		}
		if len(deleted) != 1 || deleted[0] != "rl:account:user-42" {
			t.Errorf("deleted = %v, want [rl:account:user-42]", deleted)
		}
	})

	t.Run("fails open on runner error", func(t *testing.T) {
		boom := errors.New("connection refused")
		l := ratelimit.New(&stubRunner{
			evalFn: func(context.Context, string, []string, ...any) (any, error) { return nil, boom },
			delFn:  func(context.Context, ...string) error { return boom },
		}, true)

		res, err := l.Allow(t.Context(), ratelimit.DimIP, "1.2.3.4", testRule)
		if !res.Allowed {
			t.Error("expected fail-open Allowed=true on runner error")
		}
		if !errors.Is(err, boom) {
			t.Errorf("expected wrapped runner error, got %v", err)
		}
		if err := l.Reset(t.Context(), ratelimit.DimIP, "1.2.3.4"); !errors.Is(err, boom) {
			t.Errorf("Reset error = %v, want %v", err, boom)
		}
	})

	t.Run("fails open on nil runner when enabled", func(t *testing.T) {
		l := ratelimit.New(nil, true)
		res, err := l.Allow(t.Context(), ratelimit.DimIP, "1.2.3.4", testRule)
		if !res.Allowed || err == nil {
			t.Fatalf("nil runner Allow = %+v, %v; want Allowed=true and error", res, err)
		}
		if err := l.Reset(t.Context(), ratelimit.DimIP, "1.2.3.4"); err == nil {
			t.Fatal("nil runner Reset expected error")
		}
	})

	t.Run("fails open on malformed script reply", func(t *testing.T) {
		replies := []any{
			"not-a-slice",
			[]any{int64(1), int64(2)},
			[]any{"bad", int64(0), int64(0)},
			[]int64{1},
		}
		for _, reply := range replies {
			l := ratelimit.New(&stubRunner{
				evalFn: func(context.Context, string, []string, ...any) (any, error) { return reply, nil },
				delFn:  func(context.Context, ...string) error { return nil },
			}, true)
			res, err := l.Allow(t.Context(), ratelimit.DimIP, "1.2.3.4", testRule)
			if !res.Allowed || err == nil {
				t.Errorf("malformed reply %#v => %+v, %v; want Allowed=true and error", reply, res, err)
			}
		}
	})
}

func TestKeyFormat(t *testing.T) {
	t.Parallel()
	if got, want := ratelimit.Key(ratelimit.DimIP, "1.2.3.4"), "rl:ip:1.2.3.4"; got != want {
		t.Errorf("Key() = %q, want %q", got, want)
	}
	if got, want := ratelimit.Key(ratelimit.DimGlobal, ""), "rl:global:"; got != want {
		t.Errorf("Key() = %q, want %q", got, want)
	}
}

func TestRetryAfterSecondsRoundsUp(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   time.Duration
		want int
	}{
		{-time.Second, 1},
		{0, 1},
		{time.Millisecond, 1},
		{999 * time.Millisecond, 1},
		{time.Second, 1},
		{1500 * time.Millisecond, 2},
		{90 * time.Second, 90},
	}
	for _, tc := range cases {
		if got := (ratelimit.Result{RetryAfter: tc.in}).RetryAfterSeconds(); got != tc.want {
			t.Errorf("RetryAfterSeconds(%v) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestConcurrentMemoryLimiter(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_700_000_000, 0)
	l := ratelimit.New(ratelimit.NewMemoryRunnerWithClock(func() time.Time { return now }), true)
	const capLimit = 25
	rule := ratelimit.Rule{Capacity: capLimit, Window: time.Minute}

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := l.Allow(t.Context(), ratelimit.DimIP, "concurrent", rule)
			if err != nil {
				t.Errorf("concurrent Allow: %v", err)
				return
			}
			if res.Allowed {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != capLimit {
		t.Fatalf("concurrent allowed = %d, want %d", got, capLimit)
	}
}

func TestTokenBucketScriptUsesRedisTime(t *testing.T) {
	t.Parallel()
	for _, needle := range []string{"redis.call('TIME')", "HMGET", "HSET", "PEXPIRE"} {
		if !strings.Contains(ratelimit.TokenBucketScript, needle) {
			t.Errorf("TokenBucketScript missing %q", needle)
		}
	}
}

func TestMemoryRunnerEvictsExpiredBuckets(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	runner := ratelimit.NewMemoryRunnerWithClock(func() time.Time { return now })
	l := ratelimit.New(runner, true)
	rule := ratelimit.Rule{Capacity: 1, Window: time.Second}

	for i := range 2048 {
		if _, err := l.Allow(t.Context(), ratelimit.DimIP, fmt.Sprintf("ip-%d", i), rule); err != nil {
			t.Fatalf("Allow(%d): %v", i, err)
		}
	}
	now = now.Add(5 * time.Second)
	for i := range 1024 {
		if _, err := l.Allow(t.Context(), ratelimit.DimIP, fmt.Sprintf("fresh-%d", i), rule); err != nil {
			t.Fatalf("Allow fresh(%d): %v", i, err)
		}
	}
}
