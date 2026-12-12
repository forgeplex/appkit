package pgtx

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit/internal/tenantplan"
)

// TenantLayout is the generated declaration of shared tables, indirect
// ownership and public read-only rows for a tenant schema.
type TenantLayout tenantplan.Layout

// ChildTable declares a tenant owner via a parent primary key.
type ChildTable = tenantplan.ChildTable

// Isolation verifies the declared layout against a single catalog snapshot.
func (l TenantLayout) Isolation() IsolationOption {
	return func(c *isolationConfig) {
		c.layout = &l
		c.exempt = append(c.exempt, l.SharedTables...)
	}
}

const sharedPolicy = "tenant_isolation_shared_read"

// ownerPredicate is deliberately also the canonical pg_get_expr representation.
// Only ASCII SQL identifiers from the checked layout are accepted. Nested
// existence checks keep every ownership edge visible, including the final
// tenant equality. A read-all scope must never authorize an indirect write.
func ownerPredicate(schema, table string, owners map[string]ChildTable, shared bool) string {
	var b strings.Builder
	depth := 0
	for c, ok := owners[table]; ok; c, ok = owners[table] {
		fmt.Fprintf(&b, "(EXISTS ( SELECT 1 FROM %s.%s WHERE ((%s.id = %s.%s) AND ", schema, c.Parent, c.Parent, c.Table, c.Column)
		table = c.Parent
		depth++
	}
	col := "tenant_id"
	if depth != 0 {
		col = table + "." + col
	}
	if shared {
		fmt.Fprintf(&b, "(%s = ''::text)", col)
	} else {
		fmt.Fprintf(&b, "(%s = %s.%s())", col, schema, fnCurrentTenant)
	}
	b.WriteString(strings.Repeat(")))", depth))
	return b.String()
}

func rootOf(table string, owners map[string]ChildTable) string {
	for c, ok := owners[table]; ok; c, ok = owners[table] {
		table = c.Parent
	}
	return table
}

// PolicySQL generates the append-only migration for the layout. Existing
// unrelated restrictive policies are preserved. Direct tenant tables without
// shared rows use the regular TenantPolicySQL migration.
func (l TenantLayout) PolicySQL(schema string) (string, error) {
	if !schemaRe.MatchString(schema) {
		return "", fmt.Errorf("pgtx: invalid schema %q", schema)
	}
	owners, err := tenantplan.Layout(l).Owners()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	names := append(slices.Clone(l.SharedRows), slices.Sorted(maps.Keys(owners))...)
	slices.Sort(names)
	for _, table := range names {
		name := quoteIdent(schema) + "." + quoteIdent(table)
		if _, ok := owners[table]; !ok {
			b.WriteString(TenantPolicySQL(schema, table))
		} else {
			fmt.Fprintf(&b, "ALTER TABLE %s ENABLE ROW LEVEL SECURITY;\nALTER TABLE %s FORCE ROW LEVEL SECURITY;\n", name, name)
			expr := ownerPredicate(schema, table, owners, false)
			fmt.Fprintf(&b, "DROP POLICY IF EXISTS %s ON %s;\nCREATE POLICY %s ON %s USING %s WITH CHECK %s;\n", policyIsolation, name, policyIsolation, name, expr, expr)
			fmt.Fprintf(&b, "DROP POLICY IF EXISTS %s ON %s;\nCREATE POLICY %s ON %s FOR SELECT USING (%s.%s());\n", policyReadAll, name, policyReadAll, name, quoteIdent(schema), fnReadAllTenants)
		}
		fmt.Fprintf(&b, "DROP POLICY IF EXISTS %s ON %s;\n", sharedPolicy, name)
		if slices.Contains(l.SharedRows, rootOf(table, owners)) {
			fmt.Fprintf(&b, "CREATE POLICY %s ON %s FOR SELECT USING %s;\n", sharedPolicy, name, ownerPredicate(schema, table, owners, true))
		}
	}
	return b.String(), nil
}

func verifyPool(ctx context.Context, pool *pgxpool.Pool, schema string, cfg isolationConfig) error {
	tr, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = tr.Rollback(c)
	}()
	if _, err = tr.Exec(ctx, "SET LOCAL search_path = pg_catalog"); err != nil {
		return err
	}
	if _, err = tr.Exec(ctx, "SET LOCAL datestyle TO 'ISO, YMD'"); err != nil {
		return err
	}
	if _, err = tr.Exec(ctx, "SET LOCAL TIME ZONE 'UTC'"); err != nil {
		return err
	}
	return verifyIsolation(ctx, tr, schema, cfg)
}

func checkLayout(ctx context.Context, db DB, schema string, l *TenantLayout, rels []isolationRelation, policies map[string][]isolationPolicy, exempt map[string]bool) (map[string]ChildTable, map[string]bool, error) {
	if l == nil {
		return nil, nil, nil
	}
	owners, err := tenantplan.Layout(*l).Owners()
	if err != nil {
		return nil, nil, err
	}
	byName := map[string]isolationRelation{}
	for _, rel := range rels {
		byName[rel.name] = rel
	}
	shared := map[string]bool{}
	for _, name := range l.SharedRows {
		if !byName[name].hasTenant {
			return nil, nil, fmt.Errorf("pgtx: sharedRows 的 %q 缺少 tenant_id", name)
		}
		shared[name] = true
	}
	if err := verifyOwnerKeys(ctx, db, schema, owners); err != nil {
		return nil, nil, err
	}
	partitions := map[string]bool{}
	for _, c := range l.TenantChildren {
		rel := byName[c.Table]
		parent := byName[c.Parent]
		root := rootOf(c.Table, owners)
		if exempt[c.Table] || rel.hasTenant || rel.kind != "r" && rel.kind != "p" || !byName[root].hasTenant || rel.columns[c.Column] == "" || parent.columns["id"] != rel.columns[c.Column] {
			return nil, nil, fmt.Errorf("pgtx: %s.%s 到 %s.id 的归属列缺失、类型不匹配或与 tenant_id 冲突", c.Table, c.Column, c.Parent)
		}
		if shared[root] {
			shared[c.Table] = true
		}
		if c.DailyPartitions {
			if rel.kind != "p" {
				return nil, nil, fmt.Errorf("pgtx: %s 不是分区父表", c.Table)
			}
			partitions[c.Table] = true
		} else if rel.kind == "p" {
			return nil, nil, fmt.Errorf("pgtx: %s 须显式声明 dailyPartitions", c.Table)
		}
	}
	if len(partitions) != 0 {
		if err := verifyLeaves(ctx, db, schema, partitions, byName, policies, exempt); err != nil {
			return nil, nil, err
		}
	}
	return owners, shared, nil
}

// A child lookup must identify exactly one owner. A partial, deferred,
// invalid or composite unique index does not establish that fact.
func verifyOwnerKeys(ctx context.Context, db DB, schema string, owners map[string]ChildTable) error {
	names := map[string]bool{}
	for _, child := range owners {
		names[child.Parent] = true
	}
	if len(names) == 0 {
		return nil
	}
	var missing []string
	err := db.QueryRow(ctx, `SELECT ARRAY(
 SELECT parent FROM unnest($2::text[]) AS p(parent)
 WHERE NOT EXISTS (
  SELECT 1 FROM pg_catalog.pg_index i
  JOIN pg_catalog.pg_class c ON c.oid=i.indrelid
  JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
  JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid AND a.attnum=i.indkey[0]
  WHERE n.nspname=$1 AND c.relname=p.parent AND a.attname='id'
    AND a.attnotnull AND NOT a.attisdropped AND i.indisvalid AND i.indisready
    AND i.indisunique AND i.indimmediate AND i.indnkeyatts=1
    AND i.indpred IS NULL AND i.indexprs IS NULL
 ))`, schema, slices.Sorted(maps.Keys(names))).Scan(&missing)
	if err != nil {
		return fmt.Errorf("pgtx: 查询归属键: %w", err)
	}
	if len(missing) > 0 {
		return fmt.Errorf("pgtx: %s 的归属列 id 必须是非空、立即生效的唯一键", strings.Join(missing, ", "))
	}
	return nil
}

var dailyRange = regexp.MustCompile(`^FOR VALUES FROM \('([^']+)'\) TO \('([^']+)'\)$`)

func matchesDay(date, bounds string) bool {
	day, err := time.Parse("20060102", date)
	if err != nil {
		return false
	}
	parts := dailyRange.FindStringSubmatch(bounds)
	if len(parts) != 3 {
		return false
	}
	for _, layout := range []string{"2006-01-02", "2006-01-02 15:04:05", "2006-01-02 15:04:05-07", "2006-01-02 15:04:05-07:00"} {
		lo, err := time.Parse(layout, parts[1])
		if err != nil || !lo.Equal(day) {
			continue
		}
		hi, err := time.Parse(layout, parts[2])
		if err == nil && hi.Equal(day.AddDate(0, 0, 1)) {
			return true
		}
	}
	return false
}

func verifyLeaves(ctx context.Context, db DB, schema string, parents map[string]bool, rels map[string]isolationRelation, policies map[string][]isolationPolicy, exempt map[string]bool) error {
	rows, err := db.Query(ctx, `SELECT p.relname,c.relname,n.nspname,
 c.relispartition AND k.partstrat='r' AND k.partnatts=1 AND NOT i.inhdetachpending,
 COALESCE(pg_get_expr(c.relpartbound,c.oid),'')
 FROM pg_inherits i JOIN pg_class p ON p.oid=i.inhparent
 JOIN pg_namespace pn ON pn.oid=p.relnamespace JOIN pg_partitioned_table k ON k.partrelid=p.oid
 JOIN pg_class c ON c.oid=i.inhrelid JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE pn.nspname=$1 AND p.relname=ANY($2::text[]) ORDER BY 1,2`, schema, slices.Sorted(maps.Keys(parents)))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var parent, table, ns, bounds string
		var leaf bool
		if err := rows.Scan(&parent, &table, &ns, &leaf, &bounds); err != nil {
			return err
		}
		rel := rels[table]
		date, ok := strings.CutPrefix(table, parent+"_p_")
		if !ok || !matchesDay(date, bounds) || !leaf || schema != ns || rel.kind != "r" || !rel.enabled || !rel.forced || len(policies[table]) != 0 || exempt[table] {
			return fmt.Errorf("pgtx: %s 分区 %s.%s 须为同 schema 的强制 RLS、无直接策略的日分区", parent, ns, table)
		}
		exempt[table] = true
	}
	return rows.Err()
}

func requireSnapshot(ctx context.Context, db DB) error {
	var ok bool
	if err := db.QueryRow(ctx, "SELECT current_setting('transaction_isolation') IN ('repeatable read','serializable') AND current_setting('transaction_read_only')='on'").Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("pgtx: 间接归属校验需要连接池或只读、可重复读的事务快照")
	}
	return nil
}
