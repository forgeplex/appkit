package pgpartition_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgpartition"
	"github.com/forgeplex/appkit/pgtx"
)

// A partition created in an earlier run whose RLS propagation failed must be
// re-propagated by the next EnsurePartitions run: the propagation pass scans
// all children missing RLS, not only the ones created in this run.
func TestEnsurePartitionsRetriesMissingTenantRLS(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	schema := fmt.Sprintf("pgpart_rls_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA IF EXISTS %s CASCADE`, schema))
	})

	if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA %s`, schema)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, pgtx.TenantScopeSQL(schema)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(`
		CREATE TABLE %s.events (
			id text NOT NULL,
			tenant_id text NOT NULL,
			created_at timestamptz NOT NULL,
			PRIMARY KEY (id, created_at)
		) PARTITION BY RANGE (created_at);
	`, schema)); err != nil {
		t.Fatal(err)
	}
	// Parent table RLS enabled, as the parent of the tenant-scoped table.
	if _, err := pool.Exec(ctx, pgtx.TenantPolicySQL(schema, "events")); err != nil {
		t.Fatal(err)
	}
	// A partition created before any RLS propagation: simulates a previous
	// run whose propagation failed (or a table whose propagation never ran).
	if _, err := pool.Exec(ctx, fmt.Sprintf(`
		CREATE TABLE %s.events_p20261101 PARTITION OF %s.events FOR VALUES FROM ('2026-11-01T00:00:00Z') TO ('2026-11-02T00:00:00Z');
	`, schema, schema)); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	if _, err := pgpartition.EnsurePartitions(ctx, pool, pgpartition.Options{
		DaysAhead: 1,
		Now:       func() time.Time { return now },
		Tables: []pgpartition.TableSpec{
			{Schema: schema, Table: "events", Action: pgpartition.ActionKeep, PropagateTenantRLS: true},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var relrowsecurity bool
	if err := pool.QueryRow(ctx, `
		SELECT c.relrowsecurity
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = 'events_p20261101'
	`, schema).Scan(&relrowsecurity); err != nil {
		t.Fatal(err)
	}
	if !relrowsecurity {
		t.Fatal("events_p20261101 is missing ENABLE ROW LEVEL SECURITY after EnsurePartitions")
	}
	var policyCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_policies
		WHERE schemaname = $1 AND tablename = 'events_p20261101' AND policyname = 'tenant_isolation'
	`, schema).Scan(&policyCount); err != nil {
		t.Fatal(err)
	}
	if policyCount != 1 {
		t.Fatalf("tenant_isolation policy count = %d, want 1", policyCount)
	}
}
