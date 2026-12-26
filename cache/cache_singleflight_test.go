package cache_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/forgeplex/appkit/cache"
)

func TestWaiterSurvivesLeaderCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := cache.New(cache.Config[string]{TTL: time.Minute})
		first, cancel := context.WithCancel(t.Context())
		defer cancel()
		load := func(ctx context.Context, _ string) (string, bool, error) {
			select {
			case <-ctx.Done():
				return "", false, ctx.Err()
			case <-time.After(time.Second):
				return "loaded", true, nil
			}
		}
		go func() { _, _ = c.Get(first, "k", load) }()
		synctest.Wait()
		type result struct {
			v   string
			err error
		}
		done := make(chan result, 1)
		go func() {
			v, err := c.Get(t.Context(), "k", load)
			done <- result{v, err}
		}()
		synctest.Wait()
		if c.Stats().Misses != 2 {
			t.Fatal("second caller never joined the miss")
		}
		cancel()
		got := <-done
		if got.err != nil || got.v != "loaded" {
			t.Errorf("live waiter got %q, %v, want loaded, nil", got.v, got.err)
		}
	})
}

// Guard the existing time bound when evaluating a change to cancellation handling.
func TestSingleLoaderHonorsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := cache.New(cache.Config[string]{TTL: time.Minute})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		_, err := c.Get(ctx, "k", func(ctx context.Context, _ string) (string, bool, error) {
			select {
			case <-ctx.Done():
				return "", false, ctx.Err()
			case <-time.After(time.Minute):
				return "late", true, nil
			}
		})
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
			t.Errorf("single caller waited %v, err=%v, want prompt timeout", time.Since(start), err)
		}
	})
}

func TestSharedUpstreamTimeoutIsNotRetried(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := cache.New(cache.Config[string]{TTL: time.Minute})
		calls := 0
		load := func(context.Context, string) (string, bool, error) {
			calls++
			time.Sleep(time.Second)
			return "", false, context.DeadlineExceeded
		}
		errs := make(chan error, 2)
		for range 2 {
			go func() {
				_, err := c.Get(t.Context(), "k", load)
				errs <- err
			}()
			synctest.Wait()
		}
		for range 2 {
			if err := <-errs; !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
		}
		if calls != 1 {
			t.Fatalf("upstream timeout made %d calls", calls)
		}
	})
}
