package pgtx_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/tx"
)

func TestLayoutRejectsContradictoryOwnership(t *testing.T) {
	child := pgtx.ChildTable{Table: "details", Parent: "orders", Column: "owner_id"}
	for _, layout := range []pgtx.TenantLayout{
		{SharedTables: []string{"orders"}, TenantChildren: []pgtx.ChildTable{child}},
		{SharedRows: []string{"details"}, TenantChildren: []pgtx.ChildTable{child}},
		{TenantChildren: []pgtx.ChildTable{child, child}},
		{TenantChildren: []pgtx.ChildTable{child, {Table: "orders", Parent: "details", Column: "detail_id"}}},
		{TenantChildren: []pgtx.ChildTable{{Table: "other.details", Parent: "orders", Column: "owner_id"}}},
	} {
		if _, err := layout.PolicySQL("scope"); err == nil {
			t.Fatal(layout)
		}
	}
}

func TestLayoutOwnershipSnapshot(t *testing.T) {
	admin := dbtest.Pool(t)
	login := testRole(t, admin, "layout")
	user := login.Config().ConnConfig.User
	ctx := t.Context()
	layout := pgtx.TenantLayout{
		SharedTables: []string{"dictionary"},
		SharedRows:   []string{"catalog"},
		TenantChildren: []pgtx.ChildTable{
			{Table: "revisions", Column: "catalog_id", Parent: "catalog"},
			{Table: "records", Column: "revision_id", Parent: "revisions", DailyPartitions: true},
		},
	}
	schema := dbtest.Schema(t, admin, "ownership", func(s string) string {
		ddl, err := layout.PolicySQL(s)
		if err != nil {
			t.Fatal(err)
		}
		return pgtx.TenantScopeSQL(s) + fmt.Sprintf(`
    CREATE TABLE %[1]s.catalog(id int PRIMARY KEY,tenant_id text NOT NULL);
    CREATE INDEX ON %[1]s.catalog(tenant_id);
    CREATE TABLE %[1]s.revisions(id int PRIMARY KEY,catalog_id int NOT NULL REFERENCES %[1]s.catalog);
    CREATE TABLE %[1]s.records(revision_id int NOT NULL REFERENCES %[1]s.revisions, day date NOT NULL) PARTITION BY RANGE(day);
    CREATE TABLE %[1]s.records_p_20260101 PARTITION OF %[1]s.records FOR VALUES FROM ('2026-01-01') TO ('2026-01-02');
    ALTER TABLE %[1]s.records_p_20260101 ENABLE ROW LEVEL SECURITY;
    ALTER TABLE %[1]s.records_p_20260101 FORCE ROW LEVEL SECURITY;
    CREATE TABLE %[1]s.dictionary (id int PRIMARY KEY);
    INSERT INTO %[1]s.catalog VALUES (1,'alpha'),(2,'beta'),(3,'');
    INSERT INTO %[1]s.revisions VALUES (1,1),(2,2),(3,3);
    INSERT INTO %[1]s.records VALUES (1,'2026-01-01'),(2,'2026-01-01'),(3,'2026-01-01');
    GRANT USAGE ON SCHEMA %[1]s TO %[2]s;
    GRANT SELECT,INSERT,UPDATE,DELETE ON ALL TABLES IN SCHEMA %[1]s TO %[2]s;
    `, s, user) + ddl
	})
	verify := func() error {
		return pgtx.VerifyTenantRLS(ctx, login, schema, pgtx.TenantTarget(user), layout.Isolation())
	}
	if err := verify(); err != nil {
		t.Fatal(err)
	}
	tr := pgtx.NewTenant(login)
	alpha := callctx.With(ctx, callctx.Meta{TenantID: "alpha"})
	for _, all := range []bool{false, true} {
		c, want := alpha, 2
		if all {
			c, want = tx.WithReadAllTenants(alpha), 3
		}
		if err := tr.Do(c, func(tc context.Context) error {
			w := pgtx.Bound(tc, login)
			for _, table := range []string{"catalog", "revisions", "records", "records_p_20260101"} {
				var got int
				if err := w.QueryRow(tc, "SELECT count(*) FROM "+schema+"."+table).Scan(&got); err != nil {
					return err
				}
				expected := want
				if table == "records_p_20260101" {
					expected = 0
				}
				if got != expected {
					t.Fatalf("%s: all=%v got=%d want=%d", table, all, got, expected)
				}
			}
			tag, err := w.Exec(tc, "DELETE FROM "+schema+".records WHERE revision_id>1")
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 0 {
				t.Fatalf("deleted another tenant's or shared rows with readAll=%v", all)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []int{2, 3} {
		err := tr.Do(tx.WithReadAllTenants(alpha), func(tc context.Context) error {
			_, e := pgtx.Bound(tc, login).Exec(tc, "INSERT INTO "+schema+".records VALUES ($1,'2026-01-01')", id)
			return e
		})
		if err == nil {
			t.Fatalf("accepted non-owner write %d", id)
		}
	}
	if err := tr.Do(alpha, func(tc context.Context) error {
		_, e := pgtx.Bound(tc, login).Exec(tc, "INSERT INTO "+schema+".records VALUES (1,'2026-01-01')")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	ddl, err := layout.PolicySQL(schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mutate, restore string }{
		{"ALTER TABLE " + schema + ".revisions NO FORCE ROW LEVEL SECURITY", ddl},
		{"ALTER POLICY tenant_isolation ON " + schema + ".records WITH CHECK (true)", ddl},
		{"ALTER POLICY tenant_isolation_shared_read ON " + schema + ".catalog USING (true)", ddl},
		{"CREATE POLICY extra ON " + schema + ".records USING (true)", "DROP POLICY extra ON " + schema + ".records"},
		{"CREATE POLICY extra ON " + schema + ".records_p_20260101 USING (true)", "DROP POLICY extra ON " + schema + ".records_p_20260101"},
		{"ALTER TABLE " + schema + ".records_p_20260101 RENAME TO records_p_20260102", "ALTER TABLE " + schema + ".records_p_20260102 RENAME TO records_p_20260101"},
		{"ALTER TABLE " + schema + ".records_p_20260101 RENAME TO unexpected", "ALTER TABLE " + schema + ".unexpected RENAME TO records_p_20260101"},
	} {
		if _, err := admin.Exec(ctx, tc.mutate); err != nil {
			t.Fatal(err)
		}
		if err := verify(); err == nil {
			t.Fatalf("accepted %s", tc.mutate)
		}
		if _, err := admin.Exec(ctx, tc.restore); err != nil {
			t.Fatal(err)
		}
		if err := verify(); err != nil {
			t.Fatal(err)
		}
	}
}
