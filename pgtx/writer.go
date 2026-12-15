package pgtx

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/delegation"
	"github.com/forgeplex/appkit/tx"
)

// ErrWriterScope reports a mismatched, suspended or expired atomic writer.
var ErrWriterScope = errors.New("pgtx: 原子写入的事务、执行器、角色或租户作用域不匹配")

type transactionFrame struct {
	parent     *transactionFrame
	pool       *pgxpool.Pool
	live, busy atomic.Bool
}

type writerKey struct{}

// Writer is a sqlc DBTX valid only inside the owning write transaction.
// It cannot begin, commit, roll back or fall back to a pool. Like pgx.Tx it
// must be used sequentially. Do not retain rows, batches or the writer.
type Writer struct {
	frame   *transactionFrame
	scope   transactionScope
	tenant  string
	role    string
	invalid atomic.Bool
	atomic  bool
}

var _ DB = (*Writer)(nil)

// Atomic supplies the persistence adapter with a capability bound to one
// transaction. Nested calls use a savepoint on the same datasource. A scope
// error invalidates this write set even if its caller discards the error.
// Tenant writers require one tenant. Cross-tenant reads belong in View.
func (t *Transactor) Atomic(ctx context.Context, fn func(context.Context, *Writer) error) error {
	if t == nil || t.pool == nil || fn == nil || ctx == nil {
		return ErrWriterScope
	}
	if outer, ok := ctx.Value(scopeKey{}).(transactionMarker); ok {
		if outer.frame == nil || outer.frame.pool != t.pool || !outer.frame.live.Load() || outer.frame.busy.Load() || !tx.HasTx(ctx) {
			return ErrWriterScope
		}
	} else if tx.HasTx(ctx) {
		return ErrWriterScope
	}
	if t.tenant && (callctx.From(ctx).TenantID == "" || tx.ReadsAllTenants(ctx)) {
		return ErrWriterScope
	}
	invoke := func(tc context.Context) error {
		w := Bound(tc, t.pool)
		if _, err := w.checked(tc); err != nil {
			return err
		}
		w.atomic = true
		if w.scope.tenant && !w.scope.readAll {
			tc = delegation.Bind(tc, w.scope.tenantID, func(c context.Context) bool {
				// Exec still checks the database role and tenant before every SQL statement.
				m, ok := c.Value(scopeKey{}).(transactionMarker)
				cur, has := tx.Value(c).(pgx.Tx)
				return ok && has && m.frame == w.frame && sameTx(cur, m.handle) &&
					c.Value(writerKey{}) == w && !w.invalid.Load() && w.frame.live.Load() &&
					!w.frame.busy.Load() && !tx.ReadsAllTenants(c) && c.Err() == nil
			})
		}
		return fn(tc, w)
	}
	if tx.HasTx(ctx) {
		return t.Do(ctx, func(tc context.Context) error { return withWriter(tc, t.pool, invoke) })
	}
	return t.Do(ctx, invoke)
}

// Every write transaction has one scoped executor. A Do savepoint inherits
// its parent's executor. A nested Atomic receives a shorter-lived capability.
func withWriter(tc context.Context, pool *pgxpool.Pool, fn func(context.Context) error) error {
	m := tc.Value(scopeKey{}).(transactionMarker)
	w := &Writer{frame: m.frame, scope: m.scope, tenant: callctx.From(tc).TenantID, role: pool.Config().ConnConfig.User}
	defer w.invalid.Store(true)
	err := fn(context.WithValue(tc, writerKey{}, w))
	if w.invalid.Load() {
		return errors.Join(ErrWriterScope, err)
	}
	return err
}

func (w *Writer) reject() error {
	if w != nil {
		w.invalid.Store(true)
	}
	return ErrWriterScope
}

// CheckWriter rejects all sinks except the writer bound by this transaction.
// A raw pool, a pgx.Tx and a caller-created tx marker cannot serve as proof.
func CheckWriter(ctx context.Context, db DB) error {
	provided, _ := db.(*Writer)
	if ctx == nil {
		return provided.reject()
	}
	bound, _ := ctx.Value(writerKey{}).(*Writer)
	if bound == nil || bound != provided || provided.invalid.Load() || !tx.HasTx(ctx) {
		if bound != nil {
			bound.invalid.Store(true)
		}
		return provided.reject()
	}
	return nil
}

func (w *Writer) checked(ctx context.Context) (pgx.Tx, error) {
	if w == nil || w.frame == nil || w.invalid.Load() || !w.frame.live.Load() || CheckWriter(ctx, w) != nil {
		return nil, w.reject()
	}
	if err := ctx.Err(); err != nil {
		w.invalid.Store(true)
		return nil, err
	}
	m, ok := ctx.Value(scopeKey{}).(transactionMarker)
	cur, has := tx.Value(ctx).(pgx.Tx)
	if !ok || !has || !sameTx(cur, m.handle) || m.scope != w.scope || tx.ReadsAllTenants(ctx) != w.scope.readAll ||
		callctx.From(ctx).TenantID != w.tenant || m.frame == nil || m.frame.busy.Load() || m.frame.pool != w.frame.pool {
		return nil, w.reject()
	}
	// Only the exact frame and its live savepoints belong to this writer.
	for frame := m.frame; ; frame = frame.parent {
		if frame == nil || !frame.live.Load() {
			return nil, w.reject()
		}
		if frame == w.frame {
			break
		}
	}
	// A live context alone cannot attest to SET LOCAL ROLE or changed GUCs.
	// Check on the selected transaction immediately before the statement.
	var role, session, tenant, scope string
	if err := cur.QueryRow(ctx, `SELECT current_user::text, session_user::text,
 COALESCE(current_setting('app.tenant_id',true),''),
 COALESCE(current_setting('app.tenant_scope',true),'')`).Scan(&role, &session, &tenant, &scope); err != nil {
		w.invalid.Store(true)
		return nil, fmt.Errorf("pgtx: 核验原子事务: %w", err)
	}
	expectedScope := ""
	if w.scope.tenant && w.scope.readAll {
		expectedScope = "all"
	}
	if role != w.role || session != w.role || tenant != w.scope.tenantID || scope != expectedScope {
		return nil, w.reject()
	}
	return cur, nil
}

func (w *Writer) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	db, err := w.checked(ctx)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	return db.Exec(ctx, sql, args...)
}
func (w *Writer) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	db, err := w.checked(ctx)
	if err != nil {
		return nil, err
	}
	return db.Query(ctx, sql, args...)
}
func (w *Writer) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	db, err := w.checked(ctx)
	if err != nil {
		return rejected{err}
	}
	return db.QueryRow(ctx, sql, args...)
}
func (w *Writer) SendBatch(ctx context.Context, batch *pgx.Batch) pgx.BatchResults {
	db, err := w.checked(ctx)
	if err != nil {
		return rejected{err}
	}
	return db.SendBatch(ctx, batch)
}

type rejected struct{ err error }

func (r rejected) Scan(...any) error                { return r.err }
func (r rejected) Exec() (pgconn.CommandTag, error) { return pgconn.CommandTag{}, r.err }
func (r rejected) Query() (pgx.Rows, error)         { return nil, r.err }
func (r rejected) QueryRow() pgx.Row                { return r }
func (r rejected) Close() error                     { return r.err }
