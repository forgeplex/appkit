package pgtx_test

import (
	"context"
	"errors"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/tx"
	"testing"
)

func TestBatchReadScopeRestored(t *testing.T) {
	pool := testRole(t, dbtest.Pool(t), "narrow")
	ctx := tx.WithReadAllTenants(callctx.With(t.Context(), callctx.Meta{TenantID: "operator"}))
	verify := func(tc context.Context, id string, all bool) error {
		if callctx.From(tc).TenantID != id || tx.ReadsAllTenants(tc) != all {
			return errors.New("unexpected context scope")
		}
		var tenant, scope string
		if err := pgtx.Bound(tc, pool).QueryRow(tc, "select current_setting('app.tenant_id',true),current_setting('app.tenant_scope',true)").Scan(&tenant, &scope); err != nil {
			return err
		}
		if id != tenant || (scope == "all") != all {
			return errors.New("unexpected database scope")
		}
		return nil
	}
	allow := func(context.Context, string) error { return nil }
	err := pgtx.NewTenant(pool).Do(ctx, func(outer context.Context) error {
		if err := verify(outer, "operator", true); err != nil {
			return err
		}
		if err := pgtx.WithinTenantBatch(outer, pool, "child", allow, func(child context.Context) error {
			if err := verify(child, "child", false); err != nil {
				return err
			}
			if err := pgtx.WithinTenantBatch(child, pool, "parent", allow, func(parent context.Context) error { return verify(parent, "parent", false) }); err != nil {
				return err
			}
			return verify(child, "child", false)
		}); err != nil {
			return err
		}
		return verify(outer, "operator", true)
	})
	if err != nil {
		t.Fatal(err)
	}
}
