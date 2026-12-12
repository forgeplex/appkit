package cache_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/forgeplex/appkit/cache"
)

func TestKeyRejectsAmbiguousComponent(t *testing.T) {
	for _, x := range []struct{ prefix, tenant, segment string }{
		{"bad\x00prefix", "a", "item"}, {"records", "a\x00b", "item"}, {"records", "a", "b\x00item"},
	} {
		if _, err := cache.NewKeyBuilder(x.prefix).Key(tenantCtx(x.tenant), x.segment); !errors.Is(err, cache.ErrInvalidKey) {
			t.Fatal(err)
		}
	}
}

func TestControlReadsUseAuthoritativeValue(t *testing.T) {
	// A test-only owning service. An immediate control always reads the
	// authority even while an unrelated view can tolerate bounded staleness.
	ctx := tenantCtx("a")
	key, err := cache.NewKeyBuilder("view").Key(ctx, "item")
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Unix(0, 0)
	c := cache.New(cache.Config[bool]{TTL: time.Second, Now: func() time.Time { return clock }})
	enabled := true
	reads := 0
	current := func() bool { reads++; return enabled }
	view := func() bool {
		v, err := c.Get(ctx, key, func(context.Context, string) (bool, bool, error) { return current(), true, nil })
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if !view() {
		t.Fatal("initial view")
	}
	enabled = false
	if current() || !view() || reads != 2 {
		t.Fatal("control must observe the change before expiry", reads)
	}
	clock = clock.Add(time.Second)
	if view() || reads != 3 {
		t.Fatal("expired view", reads)
	}
}
