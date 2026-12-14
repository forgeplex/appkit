package pgtx_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
)

type factModule struct{ verify appkit.HookFunc }

func (f factModule) Name() string                        { return "facts" }
func (f factModule) Register(reg *appkit.Registry) error { reg.Setup(f.verify); return nil }

func TestFactTenantSetup(t *testing.T) {
	admin := dbtest.Pool(t)
	for _, child := range []bool{false, true} {
		t.Run(fmt.Sprintf("children=%t", child), func(t *testing.T) {
			login := testRole(t, admin, "fact")
			user := login.Config().ConnConfig.User
			layout := pgtx.TenantLayout{TenantChildren: []pgtx.ChildTable{{Table: "details", Parent: "orders", Column: "order_id"}}}
			opts := []pgtx.IsolationOption{pgtx.TenantTarget(user)}
			if child {
				opts = append(opts, layout.Isolation())
			}
			schema := dbtest.Schema(t, admin, "fact", func(s string) string {
				sql := pgtx.TenantScopeSQL(s) + outbox.FactMigrationSQL(s, true)
				if child {
					ddl, err := layout.PolicySQL(s)
					if err != nil {
						t.Fatal(err)
					}
					sql += fmt.Sprintf(`CREATE TABLE %[1]s.orders(id int PRIMARY KEY, tenant_id text NOT NULL);
 CREATE INDEX ON %[1]s.orders(tenant_id); CREATE TABLE %[1]s.details(id int PRIMARY KEY,order_id int NOT NULL REFERENCES %[1]s.orders);`, s) + pgtx.TenantPolicySQL(s, "orders") + ddl
				}
				return sql + fmt.Sprintf(`GRANT USAGE ON SCHEMA %[1]s TO %[2]s;
 GRANT SELECT,INSERT,UPDATE ON ALL TABLES IN SCHEMA %[1]s TO %[2]s;`, s, user)
			})
			verify := func() error {
				called := false
				mod := factModule{func(ctx context.Context) error {
					called = true
					return pgtx.VerifyTenantRLS(ctx, login, schema, opts...)
				}}
				err := appkit.New([]appkit.Module{mod}, appkit.Headless()).BuildHandlers(t.Context())
				if !called {
					t.Fatal("setup not run", err)
				}
				return err
			}
			if err := verify(); err != nil {
				t.Fatal(err)
			}
			tx := pgtx.NewTenant(login)
			for _, tenant := range []string{"alpha", "beta"} {
				ctx := callctx.With(t.Context(), callctx.Meta{TenantID: tenant})
				err := tx.Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
					_, err := outbox.ReceiveFact(tc, w, schema, outbox.Fact{Consumer: "orders", Key: "same", Evidence: []byte(tenant)}, func(outbox.Fact) (outbox.FactDecision, error) {
						return outbox.FactDecision{Status: outbox.Waiting}, nil
					})
					if err != nil {
						return err
					}
					var count int
					if err := w.QueryRow(tc, "SELECT count(*) FROM "+schema+".business_facts").Scan(&count); err != nil {
						return err
					}
					if count != 1 {
						return fmt.Errorf("visible facts: %d", count)
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := admin.Exec(t.Context(), "ALTER TABLE "+schema+".business_facts NO FORCE ROW LEVEL SECURITY"); err != nil {
				t.Fatal(err)
			}
			if err := verify(); err == nil {
				t.Fatal("accepted a fact table without forced RLS")
			}
		})
	}
}
