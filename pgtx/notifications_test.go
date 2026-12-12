package pgtx_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/tx"
)

func TestNotificationScope(t *testing.T) {
	pool := dbtest.Pool(t)
	listener := testRole(t, pool, "listen")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := pgtx.Notify(ctx, pool, "bad-name", ""); err == nil {
		t.Fatal("invalid channel")
	}
	if err := pgtx.ReceiveNotifications(ctx, pool, "ok", nil); err == nil {
		t.Fatal("nil receiver")
	}
	name := fmt.Sprintf("notice_%d", time.Now().UnixNano())
	got := make(chan string, 8)
	done := make(chan error, 1)
	sub, stop := context.WithCancel(ctx)
	defer stop()
	go func() {
		done <- pgtx.ReceiveNotifications(sub, listener, name, func(s string) {
			select {
			case got <- s:
			case <-sub.Done():
			}
		})
	}()
	// LISTEN takes effect at commit. A probe round-trip proves readiness
	// without assuming a duration for connection establishment.
ready:
	for {
		if err := pgtx.Notify(ctx, pool, name, "ready"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-got:
			break ready
		case err := <-done:
			t.Fatalf("listen: %v", err)
		case <-time.After(10 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	tr := pgtx.New(pool)
	abort := errors.New("rollback")
	if err := tr.Do(ctx, func(tc context.Context) error {
		if err := pgtx.ReceiveNotifications(tc, pool, name, func(string) {}); err == nil {
			t.Fatal("LISTEN in transaction")
		}
		if err := pgtx.Notify(tc, pool, name, "aborted"); err != nil {
			return err
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	for _, mode := range []string{"other pool", "stripped"} {
		err := tr.Do(ctx, func(tc context.Context) error {
			if mode == "other pool" {
				return pgtx.Notify(tc, listener, name, "mismatch")
			}
			return pgtx.Notify(tx.Strip(tc), pool, name, "mismatch")
		})
		if !errors.Is(err, pgtx.ErrWriterScope) {
			t.Fatalf("%s: %v", mode, err)
		}
	}
	if err := tr.Do(ctx, func(tc context.Context) error { return pgtx.Notify(tc, pool, name, "committed") }); err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case p := <-got:
			if p == "ready" {
				continue
			}
			if p != "committed" {
				t.Fatalf("non-committed signal %q", p)
			}
		case err := <-done:
			t.Fatalf("receive: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		break
	}
	stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("listener: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("listener did not stop")
	}
	if n := listener.Stat().AcquiredConns(); n != 0 {
		t.Fatalf("listener retained %d connections", n)
	}
}
