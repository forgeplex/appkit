package pgtx_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgtx"
)

func TestScopedTenantBatch(t *testing.T) {
	admin := dbtest.Pool(t)
	pool := testRole(t, admin, "batch")
	schema := dbtest.Schema(t, admin, "tenantbatch", func(s string) string {
		return pgtx.TenantScopeSQL(s) + fmt.Sprintf(`
 CREATE TABLE %[1]s.rows_written (tenant_id text NOT NULL, txn bigint NOT NULL DEFAULT txid_current());
 GRANT USAGE ON SCHEMA %[1]s TO %[2]s;
 GRANT INSERT,SELECT ON %[1]s.rows_written TO %[2]s;`, s, pool.Config().ConnConfig.User) + pgtx.TenantPolicySQL(s, "rows_written")
	})
	ctx := callctx.With(t.Context(), callctx.Meta{TenantID: "outer"})
	do := pgtx.NewTenant(pool)
	denied := errors.New("target not approved")
	allow := func(_ context.Context, target string) error {
		if target != "first" && target != "second" {
			return denied
		}
		return nil
	}
	insert := func(c context.Context) error {
		_, err := pgtx.Bound(c, pool).Exec(c, "INSERT INTO "+schema+".rows_written(tenant_id) VALUES ($1)", callctx.From(c).TenantID)
		return err
	}
	for _, mode := range []string{"denied", "wrong context", "discarded failure", "atomic", "commit"} {
		t.Run(mode, func(t *testing.T) {
			var leaked context.Context
			ran := false
			run := func(c context.Context) error {
				_ = pgtx.WithinTenantBatch(c, pool, "first", allow, func(first context.Context) error {
					ran = true
					leaked = first
					if err := insert(first); err != nil {
						return err
					}
					if mode == "wrong context" {
						return insert(c)
					}
					if mode == "discarded failure" {
						return denied
					}
					name := "second"
					if mode == "denied" {
						name = "unlisted"
					}
					return pgtx.WithinTenantBatch(first, pool, name, allow, func(second context.Context) error {
						if name == "unlisted" {
							t.Fatal("unauthorized callback executed")
						}
						return insert(second)
					})
				})
				if mode == "commit" {
					return insert(c)
				}
				return nil
			}
			var err error
			if mode == "atomic" {
				err = do.Atomic(ctx, func(c context.Context, _ *pgtx.Writer) error { return run(c) })
			} else {
				err = do.Do(ctx, run)
			}
			if mode == "commit" && err != nil {
				t.Fatal(err)
			}
			if mode != "commit" && !errors.Is(err, pgtx.ErrWriterScope) {
				t.Fatalf("missing rejection %v", err)
			}
			if ran == (mode == "atomic") {
				t.Fatalf("callback ran = %t", ran)
			}
			if leaked != nil && pgtx.Bound(leaked, pool) != nil {
				t.Fatal("escaped writer")
			}
			var total, tenants, transactions int
			if err := admin.QueryRow(ctx, "SELECT count(*),count(DISTINCT tenant_id),count(DISTINCT txn) FROM "+schema+".rows_written").Scan(&total, &tenants, &transactions); err != nil {
				t.Fatal(err)
			}
			if mode == "commit" {
				if total != 3 || tenants != 3 || transactions != 1 {
					t.Fatalf("rows=%d tenants=%d tx=%d", total, tenants, transactions)
				}
			} else if total != 0 {
				t.Fatalf("partial write: %d rows", total)
			}
		})
	}
}
