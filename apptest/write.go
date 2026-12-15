package apptest

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/delegation"
	"github.com/forgeplex/appkit/tx"
)

// InMemoryWrite runs a generated BindWrites callback with a test double.
// It models the selected tenant and callback lifetime, never SQL, rollback,
// concurrency or audit persistence. Verify those with a real PostgreSQL writer.
func InMemoryWrite[W any](ctx context.Context, fn func(context.Context, W) error, writer W) error {
	if !testing.Testing() || ctx == nil || fn == nil || tx.HasTx(ctx) || tx.ReadsAllTenants(ctx) {
		return errors.New("apptest: expected an independent in-memory test write")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A private, non-driver handle prevents a fixture from reusing a real
	// transaction. Cancellation detachment cannot extend the callback.
	type marker struct{ live atomic.Bool }
	var scope marker
	scope.live.Store(true)
	defer scope.live.Store(false)
	tc := tx.With(ctx, &scope)
	if tenant := callctx.From(ctx).TenantID; tenant != "" {
		tc = delegation.Bind(tc, tenant, func(c context.Context) bool {
			return scope.live.Load() && tx.Value(c) == &scope && c.Err() == nil && !tx.ReadsAllTenants(c)
		})
	}
	return fn(tc, writer)
}
