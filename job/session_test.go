package job

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit/internal/dbtest"
)

// Fail before the unlock reaches PostgreSQL. A canceled query can leave an
// otherwise healthy session holding its advisory lock.
type cancelUnlock struct{ triggered atomic.Bool }

func (c *cancelUnlock) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if q.SQL == "SELECT pg_advisory_unlock($1)" {
		c.triggered.Store(true)
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		return canceled
	}
	return ctx
}
func (*cancelUnlock) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestFailedUnlockDiscardsSession(t *testing.T) {
	other := dbtest.Pool(t)
	cfg := other.Config()
	cfg.MaxConns = 1
	tracer := &cancelUnlock{}
	cfg.ConnConfig.Tracer = tracer
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	name := lockName(t)
	taskErr := errors.New("task failed")
	if err := WithLock(t.Context(), pool, name, func(context.Context) error { return taskErr }); err != taskErr {
		t.Fatalf("task result changed: %v", err)
	}
	if !tracer.triggered.Load() {
		t.Fatal("unlock failure was not exercised")
	}
	// A different pool cannot re-enter a session lock. Allow PostgreSQL to
	// observe the close even when the next borrower is already waiting.
	deadline := time.Now().Add(2 * time.Second)
	for {
		err = WithLock(t.Context(), other, name, func(context.Context) error { return nil })
		if err == nil {
			break
		}
		if !errors.Is(err, ErrLocked) || time.Now().After(deadline) {
			t.Fatalf("a different session could not run the next task: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := pool.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
}
