package cache_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit/cache"
)

// The shared loader must run on a context decoupled from the leader's
// cancellation: when the leader's context is cancelled mid-load, healthy
// concurrent waiters must still receive the loaded value instead of the
// leader's cancellation error.
func TestSingleflightLeaderCancelDoesNotFailHealthyWaiters(t *testing.T) {
	t.Parallel()
	c := cache.New(cache.Config[string]{TTL: time.Minute})
	var loads atomic.Int64
	release := make(chan struct{})
	inFlight := make(chan struct{})
	loader := func(_ context.Context, key string) (string, bool, error) {
		loads.Add(1)
		close(inFlight)
		<-release
		return "v-" + key, true, nil
	}

	leaderCtx, cancel := context.WithCancel(context.Background())
	type result struct {
		v   string
		err error
	}
	leaderDone := make(chan result, 1)
	go func() {
		v, err := c.Get(leaderCtx, "k", loader)
		leaderDone <- result{v, err}
	}()
	<-inFlight // the leader is now inside the loader

	cancel() // leader's context is cancelled while the load is in flight

	// A healthy waiter must still join the shared load and succeed.
	type waitResult struct {
		v   string
		err error
	}
	waitDone := make(chan waitResult, 1)
	go func() {
		v, err := c.Get(context.Background(), "k", loader)
		waitDone <- waitResult{v, err}
	}()

	// Give the waiter a moment to pile up on the shared call, then release.
	time.Sleep(20 * time.Millisecond)
	close(release)

	w := <-waitDone
	if w.err != nil {
		t.Fatalf("healthy waiter failed: %v", w.err)
	}
	if w.v != "v-k" {
		t.Fatalf("waiter value = %q, want v-k", w.v)
	}

	l := <-leaderDone
	if l.err != nil {
		t.Fatalf("leader failed: %v", l.err)
	}
	if l.v != "v-k" {
		t.Fatalf("leader value = %q, want v-k", l.v)
	}
	if loads.Load() != 1 {
		t.Fatalf("loads = %d, want 1 (singleflight)", loads.Load())
	}

	// Waiting on a second waiter after the load completes must hit the cache.
	if v, err := c.Get(context.Background(), "k", loader); err != nil || v != "v-k" {
		t.Fatalf("cached Get = %q, %v", v, err)
	}
	if loads.Load() != 1 {
		t.Fatalf("loads after cached Get = %d, want 1", loads.Load())
	}
}

// Waiters must not observe the leader's cancellation error even when they
// arrive after the leader already returned.
func TestSingleflightLeaderCancelErrorDoesNotLeakToLaterWaiters(t *testing.T) {
	t.Parallel()
	c := cache.New(cache.Config[string]{TTL: time.Minute})
	release := make(chan struct{})
	inFlight := make(chan struct{})
	loader := func(_ context.Context, key string) (string, bool, error) {
		close(inFlight)
		<-release
		return "v-" + key, true, nil
	}
	leaderCtx, cancel := context.WithCancel(context.Background())
	leaderDone := make(chan struct{})
	go func() {
		_, _ = c.Get(leaderCtx, "k", loader)
		close(leaderDone)
	}()
	<-inFlight
	cancel()
	time.Sleep(20 * time.Millisecond)
	close(release)
	<-leaderDone

	// A fresh Get after the load completes must hit the cache, not fail.
	if v, err := c.Get(context.Background(), "k", loader); err != nil || v != "v-k" {
		t.Fatalf("Get after leader cancel = %q, %v", v, err)
	}
}

