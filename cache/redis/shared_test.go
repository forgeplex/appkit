package redis_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	appkicache "github.com/forgeplex/appkit/cache"
	appkiredis "github.com/forgeplex/appkit/cache/redis"
)

// Each test owns a disposable Redis process. Never flush a caller's server.
func testClient(t *testing.T) *redis.Client {
	t.Helper()
	if os.Getenv("APPKIT_CACHE_REDIS_TEST") != "1" {
		t.Skip("run make test-cache-redis-local with redis-server installed")
	}
	// Use a short path for the Unix socket, including on macOS.
	dir, err := os.MkdirTemp("/tmp", "appkit-redis-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "redis.sock")
	cmd := exec.CommandContext(t.Context(), "redis-server", "--port", "0", "--unixsocket", sock, "--unixsocketperm", "600", "--dir", dir, "--save", "", "--appendonly", "no", "--daemonize", "no")
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	rdb := redis.NewClient(&redis.Options{Network: "unix", Addr: sock})
	t.Cleanup(func() { _ = rdb.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		if err := rdb.Ping(ctx).Err(); err == nil {
			return rdb
		} else if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type accountView struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func newStore(t *testing.T, rdb *redis.Client) appkiredis.Store[accountView] {
	t.Helper()
	return appkiredis.New(rdb, appkiredis.Config[accountView]{
		TTL: 30 * time.Second,
	})
}

// This module also runs on its own, without a host selecting a newer cache.
func TestStandaloneKeyBoundaries(t *testing.T) {
	builder := appkicache.NewKeyBuilder("plan").WithoutTenant()
	valid, err := builder.Key(t.Context(), "group", "entry")
	if err != nil {
		t.Fatal(err)
	}
	if key, err := builder.Key(t.Context(), "group\x00entry"); err == nil || key != "" {
		t.Fatalf("accepted an ambiguous segment, same key as two segments: %t", key == valid)
	}
}

func TestGetCachesAndServesHits(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := context.Background()

	loads := 0
	loader := func(_ context.Context, key string) (accountView, bool, error) {
		loads++
		return accountView{ID: key, Status: "active"}, true, nil
	}

	v, err := st.Get(ctx, "acct:1", loader)
	if err != nil || v.ID != "acct:1" || v.Status != "active" {
		t.Fatalf("first Get = %+v, %v", v, err)
	}
	if loads != 1 {
		t.Fatalf("loads=%d, want 1", loads)
	}
	// 第二次必须命中缓存（loader 不再被调）。
	noop := func(context.Context, string) (accountView, bool, error) {
		t.Error("loader called on hit")
		return accountView{}, false, nil
	}
	v2, err := st.Get(ctx, "acct:1", noop)
	if err != nil || v2.ID != "acct:1" {
		t.Fatalf("hit Get = %+v, %v", v2, err)
	}
	if loads != 1 {
		t.Fatalf("loads=%d after hit, want 1", loads)
	}
}

func TestGetMissNotCachedWhenLoaderOptsOut(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := context.Background()

	loader := func(context.Context, string) (accountView, bool, error) {
		return accountView{}, false, nil
	}
	v, err := st.Get(ctx, "acct:none", loader)
	if err != nil {
		t.Fatal(err)
	}
	if v.ID != "" {
		t.Fatalf("expected zero value, got %+v", v)
	}
	// 仍未缓存：再调一次 loader 还会被调。
	called := 0
	loader2 := func(_ context.Context, _ string) (accountView, bool, error) {
		called++
		return accountView{ID: "x"}, true, nil
	}
	if _, err := st.Get(ctx, "acct:none", loader2); err != nil {
		t.Fatal(err)
	}
	if called != 1 {
		t.Fatalf("loader2 called %d times, want 1 (ok=false must not cache)", called)
	}
}

func TestInvalidateForcesReload(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := context.Background()

	val := accountView{ID: "acct:inv", Status: "active"}
	loader := func(context.Context, string) (accountView, bool, error) { return val, true, nil }
	if _, err := st.Get(ctx, "acct:inv", loader); err != nil {
		t.Fatal(err)
	}
	if err := st.Invalidate(ctx, "acct:inv"); err != nil {
		t.Fatal(err)
	}
	// 失效后必须回源。
	called := 0
	loader2 := func(_ context.Context, _ string) (accountView, bool, error) {
		called++
		val.Status = "frozen"
		return val, true, nil
	}
	v, err := st.Get(ctx, "acct:inv", loader2)
	if err != nil {
		t.Fatal(err)
	}
	if called != 1 || v.Status != "frozen" {
		t.Fatalf("after invalidate: called=%d v=%+v, want reload", called, v)
	}
}

func TestInvalidatePrefixSweepsIndexedKeys(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := context.Background()

	loader := func(_ context.Context, key string) (accountView, bool, error) {
		return accountView{ID: key, Status: "active"}, true, nil
	}
	// 写入同前缀多个 key + 一个不同前缀的 key。
	for _, k := range []string{"m1:acct", "m1:fee:usd", "m1:fee:brl", "m2:acct"} {
		if _, err := st.Get(ctx, k, loader); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := st.InvalidatePrefix(ctx, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if removed != 3 {
		t.Fatalf("InvalidatePrefix removed %d, want 3", removed)
	}
	// m1 的 key 必须回源；m2 的 key 仍命中缓存。
	m1Calls := 0
	m1Loader := func(_ context.Context, _ string) (accountView, bool, error) {
		m1Calls++
		return accountView{ID: "m1"}, true, nil
	}
	if _, err := st.Get(ctx, "m1:acct", m1Loader); err != nil {
		t.Fatal(err)
	}
	if m1Calls != 1 {
		t.Fatalf("m1:acct reloaded %d times, want 1", m1Calls)
	}
	m2Calls := 0
	m2Loader := func(context.Context, string) (accountView, bool, error) {
		m2Calls++
		return accountView{}, false, nil
	}
	if _, err := st.Get(ctx, "m2:acct", m2Loader); err != nil {
		t.Fatal(err)
	}
	if m2Calls != 0 {
		t.Fatalf("m2:acct should still be cached (loader called %d)", m2Calls)
	}
}

func TestFailOpenOnRedisDown(t *testing.T) {
	// 指向一个必然连不上的地址，模拟 Redis 故障。
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"}) // 端口 1 无服务
	defer rdb.Close()
	st := appkiredis.New(rdb, appkiredis.Config[accountView]{TTL: 30 * time.Second})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// 读路径：Redis 故障必须降级为 miss，loader 正常回源（fail-open）。
	loader := func(_ context.Context, key string) (accountView, bool, error) {
		return accountView{ID: key, Status: "active"}, true, nil
	}
	v, err := st.Get(ctx, "acct:fo", loader)
	if err != nil {
		t.Fatalf("Get with Redis down must fail-open, got err=%v", err)
	}
	if v.ID != "acct:fo" {
		t.Fatalf("fail-open value = %+v", v)
	}

	// 写路径：失效失败返回 ErrUnavailable，但不 panic。
	err = st.Invalidate(ctx, "acct:fo")
	if err == nil {
		t.Fatal("Invalidate with Redis down should report error")
	}
	if !errors.Is(err, appkiredis.ErrUnavailable) {
		t.Fatalf("Invalidate err = %v, want ErrUnavailable", err)
	}
}

func TestCorruptEntryDegradesToMiss(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := context.Background()

	// 直接往 Redis 塞一个非法 JSON，模拟 schema 漂移/损坏条目。
	if err := rdb.Set(ctx, "appkit:cache:v1:acct:bad", "{not json", 30*time.Second).Err(); err != nil {
		t.Fatal(err)
	}
	called := 0
	loader := func(_ context.Context, key string) (accountView, bool, error) {
		called++
		return accountView{ID: key, Status: "reloaded"}, true, nil
	}
	v, err := st.Get(ctx, "acct:bad", loader)
	if err != nil {
		t.Fatalf("corrupt entry must degrade to miss, got err=%v", err)
	}
	if called != 1 || v.Status != "reloaded" {
		t.Fatalf("corrupt entry: called=%d v=%+v", called, v)
	}
}

func TestNilClientPanics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on nil client")
		}
	}()
	appkiredis.New[accountView](nil, appkiredis.Config[accountView]{TTL: time.Second})
}

func TestNonPositiveTTLPanics(t *testing.T) {
	rdb := testClient(t)
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected panic on TTL <= 0")
		}
	}()
	appkiredis.New(rdb, appkiredis.Config[accountView]{TTL: 0})
}

// 确保 Store 接口与主模块 cache.Loader 类型别名一致（域用同一 loader 形态）。
var _ appkiredis.Loader[accountView] = appkicache.Loader[accountView](nil)

// 确保 fmt 被使用（避免 import 未用）。
var _ = fmt.Sprintf

// —— D5 版本围栏 ——

func TestSetIfVersionAcceptsMatchingAndRejectsStale(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := context.Background()

	loader := func(_ context.Context, key string) (accountView, bool, error) {
		return accountView{ID: key, Status: "v1"}, true, nil
	}
	if _, err := st.Get(ctx, "acct:fence", loader); err != nil {
		t.Fatal(err)
	}
	// 无标记时 captured=0 与「无标记」一致 → 写入成功。
	ok, err := st.SetIfVersion(ctx, "acct:fence", 0, accountView{ID: "acct:fence", Status: "v2"})
	if err != nil || !ok {
		t.Fatalf("SetIfVersion(0, no marker) = %v, %v; want true", ok, err)
	}
	// 递增标记后，旧捕获值（0）必须被拒。
	if _, err := st.BumpVersion(ctx, "acct:fence"); err != nil {
		t.Fatal(err)
	}
	ok, err = st.SetIfVersion(ctx, "acct:fence", 0, accountView{ID: "acct:fence", Status: "stale"})
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("stale captured version must be rejected")
	}
	// 当前捕获值（1）→ 接受。
	ok, err = st.SetIfVersion(ctx, "acct:fence", 1, accountView{ID: "acct:fence", Status: "v3"})
	if err != nil || !ok {
		t.Fatalf("SetIfVersion(current) = %v, %v; want true", ok, err)
	}
}

func TestBumpAndInvalidateMarkerSurvivesDataDeletion(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := context.Background()

	loader := func(_ context.Context, key string) (accountView, bool, error) {
		return accountView{ID: key, Status: "active"}, true, nil
	}
	if _, err := st.Get(ctx, "acct:surv", loader); err != nil {
		t.Fatal(err)
	}
	// 写路径：原子 bump + 删数据。
	ver, err := st.BumpAndInvalidate(ctx, "acct:surv")
	if err != nil || ver != 1 {
		t.Fatalf("BumpAndInvalidate = %d, %v; want 1", ver, err)
	}
	// 核心纪律：数据删了，标记必须还在（否则围栏对空标记形同虚设）。
	marker, err := rdb.Get(ctx, "appkit:cache:v1:ver:acct:surv").Result()
	if err != nil {
		t.Fatalf("version marker must survive data invalidation: %v", err)
	}
	if marker != "1" {
		t.Fatalf("marker = %q, want 1", marker)
	}
	// 在途读侧（捕获于 bump 前，captured=0）的写回必须被拒。
	ok, err := st.SetIfVersion(ctx, "acct:surv", 0, accountView{ID: "acct:surv", Status: "stale"})
	if err != nil {
		t.Fatal(err)
	}
	if ok {
		t.Fatal("in-flight reader with pre-bump capture must be fenced")
	}
}

func TestGetFencedWritebackRejectsValueLoadedAcrossChange(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := context.Background()

	// 模拟在途读侧竞态：loader 执行期间（= 捕获版本之后、写回之前）发生了一次
	// bump。用 loader 内部触发 bump 来构造这个窗口。
	loader := func(_ context.Context, key string) (accountView, bool, error) {
		// 读侧已捕获版本（0）；此刻写路径 bump + 删数据。
		if _, err := st.BumpAndInvalidate(ctx, key); err != nil {
			t.Fatalf("mid-load bump: %v", err)
		}
		// loader 返回的是一个「可能陈旧」的值（真实场景：DB 读发起于提交前）。
		return accountView{ID: key, Status: "maybe-stale"}, true, nil
	}
	v, err := st.Get(ctx, "acct:race", loader)
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != "maybe-stale" {
		t.Fatalf("value must still be returned to caller, got %+v", v)
	}
	// 但陈旧值不得进缓存：直接查 Redis，数据键必须不存在。
	exists, err := rdb.Exists(ctx, "appkit:cache:v1:acct:race").Result()
	if err != nil {
		t.Fatal(err)
	}
	if exists != 0 {
		t.Fatal("stale value loaded across a bump must NOT be cached")
	}
}

func TestInvalidatePrefixBumpsSweptMarkers(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := context.Background()

	loader := func(_ context.Context, key string) (accountView, bool, error) {
		return accountView{ID: key, Status: "active"}, true, nil
	}
	for _, k := range []string{"m1:acct", "m2:acct"} {
		if _, err := st.Get(ctx, k, loader); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := st.InvalidatePrefix(ctx, "m1")
	if err != nil || removed != 1 {
		t.Fatalf("InvalidatePrefix = %d, %v; want 1", removed, err)
	}
	// m1 的标记必须已递增（在途读侧被围栏）。
	marker, err := rdb.Get(ctx, "appkit:cache:v1:ver:m1:acct").Result()
	if err != nil || marker != "1" {
		t.Fatalf("m1 marker = %q, %v; want 1", marker, err)
	}
	// m2 未受波及：标记仍无。
	if _, err := rdb.Get(ctx, "appkit:cache:v1:ver:m2:acct").Result(); err == nil {
		t.Fatal("m2 marker must not exist (untouched by m1 sweep)")
	}
}
