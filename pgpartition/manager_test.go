package pgpartition_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgpartition"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestParseAndPlanTable(t *testing.T) {
	t.Parallel()
	day, ok := pgpartition.ParsePartitionDate("events_p20261129")
	if !ok || day != time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("ParsePartitionDate = (%v, %v)", day, ok)
	}
	if _, ok := pgpartition.ParsePartitionDate("events_default"); ok {
		t.Fatal("expected non-date partition to return false")
	}

	now := time.Date(2026, 11, 29, 15, 0, 0, 0, time.UTC)
	existing := []string{
		"events_p20261110", // older than 14 days -> expired
		"events_p20261128", // yesterday -> already exists
		"events_p20261129", // today -> already exists
	}
	plan, err := pgpartition.PlanTable(pgpartition.TableSpec{
		Schema:        "demo",
		Table:         "events",
		Action:        pgpartition.ActionDetach,
		RetentionDays: 14,
	}, now, 2, existing)
	if err != nil {
		t.Fatal(err)
	}
	// today-1..today+2 = 4 days, 2 already exist -> 2 created (2026-11-30, 2026-12-01).
	if len(plan.CreateSQL) != 2 || len(plan.CreatedNames) != 2 {
		t.Fatalf("CreateSQL=%d CreatedNames=%d, want 2", len(plan.CreateSQL), len(plan.CreatedNames))
	}
	if plan.CreatedNames[0] != "events_p20261130" || plan.CreatedNames[1] != "events_p20261201" {
		t.Fatalf("unexpected CreatedNames: %v", plan.CreatedNames)
	}
	if len(plan.ExpireSQL) != 1 || !strings.Contains(plan.ExpireSQL[0], `DETACH PARTITION "demo"."events_p20261110" CONCURRENTLY`) {
		t.Fatalf("unexpected ExpireSQL: %v", plan.ExpireSQL)
	}

	// Reject unsafe identifiers.
	if _, err := pgpartition.PlanTable(pgpartition.TableSpec{Schema: "BadSchema", Table: "t"}, now, 1, nil); err == nil {
		t.Fatal("expected invalid identifier error")
	}

	// Cross-schema child partition must qualify expiration DDL with the child's actual schema.
	crossPlan, err := pgpartition.PlanTable(pgpartition.TableSpec{
		Schema:        "sales",
		Table:         "events",
		Action:        pgpartition.ActionDrop,
		RetentionDays: 14,
	}, now, 1, []string{"archive.events_p20261110"})
	if err != nil {
		t.Fatal(err)
	}
	if len(crossPlan.ExpireSQL) != 1 || crossPlan.ExpireSQL[0] != `DROP TABLE IF EXISTS "archive"."events_p20261110"` {
		t.Fatalf("unexpected cross-schema ExpireSQL: %v", crossPlan.ExpireSQL)
	}
}

func TestEnsurePartitionsAndPropagateRLSIntegration(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	schema := fmt.Sprintf("pgpart_%d", time.Now().UnixNano())
	role := fmt.Sprintf("pgpart_app_%d", time.Now().UnixNano())

	if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA %s`, schema)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA IF EXISTS %s CASCADE`, schema))
	})
	if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE ROLE %s NOLOGIN`, role)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf(`DROP ROLE IF EXISTS %s`, role))
	})

	if _, err := pool.Exec(ctx, pgtx.TenantScopeSQL(schema)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(`
		CREATE TABLE %s.orders (
			id text NOT NULL,
			tenant_id text NOT NULL,
			created_at timestamptz NOT NULL,
			PRIMARY KEY (id, created_at)
		) PARTITION BY RANGE (created_at);
		CREATE TABLE %s.scratch (
			id text NOT NULL,
			created_at timestamptz NOT NULL,
			PRIMARY KEY (id, created_at)
		) PARTITION BY RANGE (created_at);
		CREATE TABLE %s.plain_tbl (id text PRIMARY KEY);
	`, schema, schema, schema)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, pgtx.TenantPolicySQL(schema, "orders")); err != nil {
		t.Fatal(err)
	}
	// Pre-create an old scratch partition that should be dropped and an old orders partition to detach.
	if _, err := pool.Exec(ctx, fmt.Sprintf(`
		CREATE TABLE %s.scratch_p20261101 PARTITION OF %s.scratch FOR VALUES FROM ('2026-11-01T00:00:00Z') TO ('2026-11-02T00:00:00Z');
		CREATE TABLE %s.orders_p20261101 PARTITION OF %s.orders FOR VALUES FROM ('2026-11-01T00:00:00Z') TO ('2026-11-02T00:00:00Z');
	`, schema, schema, schema, schema)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, pgtx.TenantPolicySQL(schema, "orders_p20261101")); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	report, err := pgpartition.EnsurePartitions(ctx, pool, pgpartition.Options{
		DaysAhead: 1,
		Now:       func() time.Time { return now },
		Tables: []pgpartition.TableSpec{
			{Schema: schema, Table: "orders", Action: pgpartition.ActionDetach, RetentionDays: 7, PropagateTenantRLS: true},
			{Schema: schema, Table: "scratch", Action: pgpartition.ActionDrop, RetentionDays: 7},
			{Schema: schema, Table: "plain_tbl", Action: pgpartition.ActionKeep},
			{Schema: schema, Table: "missing_tbl", Action: pgpartition.ActionKeep},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Tables) != 4 {
		t.Fatalf("tables = %d, want 4", len(report.Tables))
	}
	if report.Tables[0].Created != 3 || report.Tables[0].Expired != 1 {
		t.Fatalf("orders report = %+v, want Created=3 Expired=1", report.Tables[0])
	}
	if report.Tables[1].Created != 3 || report.Tables[1].Expired != 1 {
		t.Fatalf("scratch report = %+v, want Created=3 Expired=1", report.Tables[1])
	}
	if report.Tables[2].SkippedReason != "not_partitioned" || report.Tables[3].SkippedReason != "table_not_found" {
		t.Fatalf("unexpected skip reasons: %+v %+v", report.Tables[2], report.Tables[3])
	}

	if _, err := pool.Exec(ctx, fmt.Sprintf(`GRANT USAGE ON SCHEMA %s TO %s; GRANT ALL ON ALL TABLES IN SCHEMA %s TO %s`, schema, role, schema, role)); err != nil {
		t.Fatal(err)
	}
	err = pool.AcquireFunc(ctx, func(c *pgxpool.Conn) error {
		defer func() { _, _ = c.Exec(context.Background(), "RESET ROLE") }()
		if _, err := c.Exec(ctx, "SET ROLE "+role); err != nil {
			return err
		}
		// v0.19.0 起 VerifyTenantRLS 走严格校验：schema 里无 tenant_id 的表
		// （scratch/plain_tbl 及 EnsurePartitions 为它们建的日期分区）必须显式
		// 豁免。分区名随时钟变化，用 CandidateExemptTables 动态构建清单而非
		// 硬编码。豁免无租户表不稀释检查价值——orders 的分区带 tenant_id、
		// 不在豁免之列，PropagateTenantRLS 若漏挂策略仍会被严格校验点出。
		exempt, err := pgtx.CandidateExemptTables(ctx, c, schema)
		if err != nil {
			return err
		}
		return pgtx.VerifyTenantRLS(ctx, c, schema, pgtx.TenantExempt(exempt...))
	})
	if err != nil {
		t.Fatalf("VerifyTenantRLS after EnsurePartitions failed: %v", err)
	}
}
