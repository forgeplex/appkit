package cache_test

import (
	"context"
	"testing"
	"time"

	"github.com/forgeplex/appkit/cache"
)

func TestCommitInvalidatesConcurrentLoad(t *testing.T) {
	for _, prefix := range []bool{false, true} {
		name := "key"
		if prefix {
			name = "prefix"
		}
		t.Run(name, func(t *testing.T) {
			c := cache.New(cache.Config[int]{TTL: time.Minute})
			ctx := t.Context()
			start, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			go func() {
				defer close(done)
				v, err := c.Get(ctx, "tenant:item", func(context.Context, string) (int, bool, error) {
					close(start)
					<-release
					return 1, true, nil
				})
				if v != 1 || err != nil {
					t.Error(v, err)
				}
			}()
			<-start
			// A concurrent committed write replaces the version. A read
			// starting now must not wait for or join the stale load.
			if prefix {
				c.InvalidatePrefix("tenant:")
			} else {
				c.Invalidate("tenant:item")
			}
			active, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			v, err := c.Get(active, "tenant:item", func(context.Context, string) (int, bool, error) { return 2, true, nil })
			cancel()
			close(release)
			<-done
			if v != 2 || err != nil {
				t.Fatalf("post-commit read: %d %v", v, err)
			}
			v, err = c.Get(ctx, "tenant:item", func(context.Context, string) (int, bool, error) { t.Fatal("fresh result lost"); return 0, false, nil })
			if v != 2 || err != nil {
				t.Fatalf("stale refill: %d %v", v, err)
			}
		})
	}
}
