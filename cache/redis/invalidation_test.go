package redis_test

import (
	"context"
	"testing"

	"github.com/redis/go-redis/v9"
)

func TestUnavailableVersionSkipsRefill(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := t.Context()
	for _, which := range []string{"read-error", "malformed"} {
		version := "appkit:cache:v1:ver:" + which
		if which == "read-error" {
			if err := rdb.SAdd(ctx, version, "bad").Err(); err != nil {
				t.Fatal(err)
			}
		} else if err := rdb.Set(ctx, version, "bad", 0).Err(); err != nil {
			t.Fatal(err)
		}
		v, err := st.Get(ctx, which, func(context.Context, string) (accountView, bool, error) {
			// The backend is writable again after the read. With no snapshot
			// a best-effort write under an assumed version 0 would be unsafe.
			if err := rdb.Del(ctx, version).Err(); err != nil {
				t.Fatal(err)
			}
			return accountView{ID: "loaded"}, true, nil
		})
		if err != nil || v.ID != "loaded" {
			t.Fatal(v, err)
		}
		if n, err := rdb.Exists(ctx, "appkit:cache:v1:"+which).Result(); err != nil || n != 0 {
			t.Errorf("%s: refilled without a snapshot, n=%d err=%v", which, n, err)
		}
	}
}

func TestInvalidationFenceAndLiteralPrefixes(t *testing.T) {
	rdb := testClient(t)
	st := newStore(t, rdb)
	ctx := t.Context()
	writer := redis.NewClient(rdb.Options())
	defer writer.Close()
	other := newStore(t, writer)
	_, err := st.Get(ctx, "catalog", func(context.Context, string) (accountView, bool, error) {
		if err := other.Invalidate(ctx, "catalog"); err != nil {
			t.Fatal(err)
		}
		return accountView{ID: "old"}, true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := other.Get(ctx, "catalog", func(context.Context, string) (accountView, bool, error) { return accountView{ID: "new"}, true, nil })
	if err != nil || fresh.ID != "new" {
		t.Fatal("stale refill", fresh, err)
	}

	const large = int64(1<<53 + 1)
	if err := rdb.Set(ctx, "appkit:cache:v1:ver:large", large-1, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if v, err := st.BumpAndInvalidate(ctx, "large"); err != nil || v != large {
		t.Fatal("version rounded", v, err)
	}
	if ok, err := st.SetIfVersion(ctx, "large", large-1, fresh); err != nil || ok {
		t.Fatal("accepted adjacent stale version", err)
	}
	if ok, err := st.SetIfVersion(ctx, "large", large, fresh); err != nil || !ok {
		t.Fatal("rejected exact version", err)
	}
	for _, key := range []string{"a*\x00item", "ab\x00item", "a?\x00item", "a[1]\x00item", "a\\b\x00item"} {
		if ok, err := st.SetIfVersion(ctx, key, 0, fresh); err != nil || !ok {
			t.Fatal(key, err)
		}
	}
	for _, prefix := range []string{"a*", "a?", "a[1]", "a\\b", "ab"} {
		n, err := st.InvalidatePrefix(ctx, prefix+"\x00")
		if err != nil || n != 1 {
			t.Fatalf("literal prefix %q swept %d: %v", prefix, n, err)
		}
	}
}
