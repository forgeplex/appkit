package pgtx

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/jobrun"
	"github.com/forgeplex/appkit/tx"
)

// ScheduledTenantBatch starts an independent maintenance transaction for
// generated tenantBatch adapters. The outer scope can enumerate tenants.
// Tenant writes still require WithinTenantBatch and its per-target approval.
func ScheduledTenantBatch(ctx context.Context, pool *pgxpool.Pool, fn func(context.Context) error) error {
	if ctx == nil || pool == nil || fn == nil || tx.HasTx(ctx) || callctx.From(ctx).TenantID != "" {
		return ErrWriterScope
	}
	_, run := jobrun.Current(ctx)
	if run == "" {
		return ErrWriterScope
	}
	return NewTenant(pool).Do(tx.WithReadAllTenants(ctx), func(tc context.Context) error {
		if err := fn(tc); err != nil {
			return err
		}
		if _, current := jobrun.Current(tc); current != run {
			return ErrWriterScope
		}
		return nil
	})
}

// WithinTenantBatch is called by the generated persistence adapter of an
// explicitly declared tenant batch. Authorization must validate the target
// against the current business operation, never merely the read-all flag.
// It cannot start a transaction, change the login, upgrade a View, or change
// the tenant of an Atomic command. Callback failure aborts the entire batch.
func WithinTenantBatch(ctx context.Context, pool *pgxpool.Pool, target string, authorize func(context.Context, string) error, fn func(context.Context) error) error {
	outer := Bound(ctx, pool)
	if outer == nil || outer.frame == nil || outer.atomic || !outer.scope.tenant || authorize == nil || fn == nil || target == "" || strings.TrimSpace(target) != target || strings.ContainsRune(target, 0) {
		return outer.reject()
	}
	if err := authorize(ctx, target); err != nil {
		outer.reject()
		return fmt.Errorf("pgtx: tenant batch authorization: %w", err)
	}
	handle, err := outer.checked(ctx)
	if err != nil {
		return err
	}
	parent := ctx.Value(scopeKey{}).(transactionMarker)
	if !parent.frame.busy.CompareAndSwap(false, true) {
		return outer.reject()
	}
	defer parent.frame.busy.Store(false)
	// A successful callback must also restore the original GUC. Any error,
	// panic or Goexit invalidates the entire parent even if recovered outside.
	restored := false
	defer func() {
		if !restored {
			outer.reject()
		}
	}()
	set := func(id string, all bool) error {
		scope := ""
		if all {
			scope = "all"
		}
		_, err := handle.Exec(ctx, "SELECT set_config('"+tenantGUC+"', $1::text, true), set_config('"+tenantScopeGUC+"', $2::text, true)", id, scope)
		return err
	}
	if err = set(target, false); err != nil {
		return err
	}
	// A tenant switch shares the PostgreSQL transaction, but starts a
	// fresh writer scope. Only Do savepoints inherit a frame chain. Linking
	// the suspended writer here would incorrectly model a tenant switch as
	// a savepoint authorized by the old writer.
	child := transactionMarker{handle: parent.handle, scope: parent.scope, frame: &transactionFrame{pool: pool}}
	child.frame.live.Store(true)
	defer child.frame.live.Store(false)
	child.scope.tenantID = target
	child.scope.readAll = false
	meta := callctx.From(ctx)
	meta.TenantID = target
	inner := context.WithValue(callctx.With(tx.WithoutReadAllTenants(ctx), meta), scopeKey{}, child)
	if err = withWriter(inner, pool, func(tc context.Context) error {
		w := Bound(tc, pool)
		if _, err := w.checked(tc); err != nil {
			return err
		}
		if err := fn(tc); err != nil {
			return err
		}
		// Also detect a last statement that changed role or tenant.
		_, err := w.checked(tc)
		return err
	}); err != nil {
		return err
	}
	if err = set(parent.scope.tenantID, parent.scope.readAll); err != nil {
		return err
	}
	restored = true
	return nil
}
