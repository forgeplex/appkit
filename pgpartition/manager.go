// Package pgpartition maintains daily PostgreSQL RANGE partitions and
// enforces retention policies (dropping expired scratch/dedupe partitions or
// concurrently detaching expired domain partitions), optionally propagating
// pgtx tenant RLS policies to newly created child partitions.
package pgpartition

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/job"
	"github.com/forgeplex/appkit/pgtx"
)

const (
	defaultDaysAhead = 14
	defaultInterval  = time.Hour
	defaultLockName  = "pgpartition.maintenance"
)

// RetentionAction specifies what happens to expired daily partitions on a table.
type RetentionAction string

const (
	ActionKeep   RetentionAction = "keep"
	ActionDetach RetentionAction = "detach"
	ActionDrop   RetentionAction = "drop"
)

// TableSpec declares a schema-qualified partitioned table and its retention policy.
type TableSpec struct {
	Schema             string
	Table              string
	Action             RetentionAction
	RetentionDays      int
	PropagateTenantRLS bool
}

// Options configures partition maintenance execution and its background appkit.Module.
type Options struct {
	Log        *slog.Logger
	Pool       *pgxpool.Pool
	LockPool   *pgxpool.Pool
	DaysAhead  int
	Interval   time.Duration
	LockName   string
	RunOnStart bool
	Tables     []TableSpec
	Now        func() time.Time
}

// MaintenancePlan holds the deterministic DDL statements planned for a table.
type MaintenancePlan struct {
	Schema       string
	Table        string
	CreateSQL    []string
	CreatedNames []string
	ExpireSQL    []string
}

// TableReport summarizes maintenance results for one configured table.
type TableReport struct {
	Schema        string
	Table         string
	SkippedReason string
	Created       int
	Expired       int
}

// Report summarizes one EnsurePartitions run across all configured tables.
type Report struct {
	Tables []TableReport
}

var (
	rePartitionDate = regexp.MustCompile(`(?:^|_)p_?(\d{8})$`)
	reSafeIdent     = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)
)

// ParsePartitionDate extracts the UTC date from a daily partition table name
// such as "events_p20261129" or "events_p_20261129".
func ParsePartitionDate(relname string) (time.Time, bool) {
	m := rePartitionDate.FindStringSubmatch(strings.TrimSpace(relname))
	if len(m) != 2 {
		return time.Time{}, false
	}
	day, err := time.Parse("20060102", m[1])
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC), true
}

// RetentionCutoff returns the exclusive UTC midnight cutoff date (todayUTC - retentionDays).
// Daily partitions strictly before this date are considered expired.
// Returns (zero, false) when retentionDays <= 0.
func RetentionCutoff(now time.Time, retentionDays int) (time.Time, bool) {
	if retentionDays <= 0 {
		return time.Time{}, false
	}
	u := now.UTC()
	today := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	return today.AddDate(0, 0, -retentionDays), true
}

// DailyPartitionName returns "<tableName>_pYYYYMMDD" for the given UTC day.
func DailyPartitionName(table string, day time.Time) string {
	return strings.TrimSpace(table) + "_p" + day.UTC().Format("20060102")
}

// PlanTable generates deterministic SQL DDL statements to:
// 1. Create missing daily RANGE partitions from today-1 through today+daysAhead.
// 2. Drop or concurrently detach expired daily partitions strictly older than RetentionDays.
func PlanTable(spec TableSpec, now time.Time, daysAhead int, existing []string) (MaintenancePlan, error) {
	schema := strings.TrimSpace(spec.Schema)
	table := strings.TrimSpace(spec.Table)
	if !reSafeIdent.MatchString(schema) || !reSafeIdent.MatchString(table) {
		return MaintenancePlan{}, fmt.Errorf("pgpartition: invalid schema/table %q.%q", spec.Schema, spec.Table)
	}
	if daysAhead <= 0 {
		daysAhead = defaultDaysAhead
	}
	u := now.UTC()
	today := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)

	existingDates := make(map[string]struct{}, len(existing))
	type parsedPart struct {
		name string
		day  time.Time
	}
	var dailies []parsedPart
	for _, name := range existing {
		if day, ok := ParsePartitionDate(name); ok {
			existingDates[day.Format("20060102")] = struct{}{}
			dailies = append(dailies, parsedPart{name: name, day: day})
		}
	}

	parentRef := pgx.Identifier{schema, table}.Sanitize()
	plan := MaintenancePlan{Schema: schema, Table: table}

	for offset := -1; offset <= daysAhead; offset++ {
		day := today.AddDate(0, 0, offset)
		if _, exists := existingDates[day.Format("20060102")]; exists {
			continue
		}
		partName := DailyPartitionName(table, day)
		if !reSafeIdent.MatchString(partName) {
			return MaintenancePlan{}, fmt.Errorf("pgpartition: invalid partition name %q", partName)
		}
		partRef := pgx.Identifier{schema, partName}.Sanitize()
		nextDay := day.AddDate(0, 0, 1)
		sql := fmt.Sprintf(
			"CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')",
			partRef,
			parentRef,
			day.Format("2006-01-02T15:04:05Z"),
			nextDay.Format("2006-01-02T15:04:05Z"),
		)
		plan.CreateSQL = append(plan.CreateSQL, sql)
		plan.CreatedNames = append(plan.CreatedNames, partName)
	}

	cutoff, hasCutoff := RetentionCutoff(now, spec.RetentionDays)
	if hasCutoff && (spec.Action == ActionDrop || spec.Action == ActionDetach) {
		slices.SortFunc(dailies, func(a, b parsedPart) int {
			if !a.day.Equal(b.day) {
				return a.day.Compare(b.day)
			}
			return strings.Compare(a.name, b.name)
		})
		for _, p := range dailies {
			if !p.day.Before(cutoff) {
				continue
			}
			if !reSafeIdent.MatchString(p.name) {
				continue
			}
			partRef := pgx.Identifier{schema, p.name}.Sanitize()
			switch spec.Action {
			case ActionDrop:
				plan.ExpireSQL = append(plan.ExpireSQL, fmt.Sprintf("DROP TABLE IF EXISTS %s", partRef))
			case ActionDetach:
				// DETACH PARTITION CONCURRENTLY must run outside an explicit transaction block.
				plan.ExpireSQL = append(plan.ExpireSQL, fmt.Sprintf("ALTER TABLE %s DETACH PARTITION %s CONCURRENTLY", parentRef, partRef))
			}
		}
	}

	return plan, nil
}

// EnsurePartitions inspects each configured table in Postgres, skips tables that
// do not exist or are not partitioned (relkind != 'p'), creates future daily
// partitions (propagating pgtx tenant RLS policies when enabled and parent has
// RLS enabled), and drops/detaches expired daily partitions.
func EnsurePartitions(ctx context.Context, pool *pgxpool.Pool, opts Options) (Report, error) {
	if pool == nil {
		pool = opts.Pool
	}
	if pool == nil || len(opts.Tables) == 0 {
		return Report{}, nil
	}
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	daysAhead := opts.DaysAhead
	if daysAhead <= 0 {
		daysAhead = defaultDaysAhead
	}

	now := nowFn().UTC()
	var report Report
	var errs []error

	for _, spec := range opts.Tables {
		tr := TableReport{Schema: spec.Schema, Table: spec.Table}
		if !reSafeIdent.MatchString(spec.Schema) || !reSafeIdent.MatchString(spec.Table) {
			errs = append(errs, fmt.Errorf("pgpartition: invalid identifier %q.%q", spec.Schema, spec.Table))
			continue
		}

		var relkind string
		var parentHasRLS bool
		err := pool.QueryRow(ctx, `
			SELECT c.relkind::text, c.relrowsecurity
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = $2
		`, spec.Schema, spec.Table).Scan(&relkind, &parentHasRLS)
		if errors.Is(err, pgx.ErrNoRows) {
			tr.SkippedReason = "table_not_found"
			report.Tables = append(report.Tables, tr)
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("pgpartition: inspect %s.%s: %w", spec.Schema, spec.Table, err))
			continue
		}
		if relkind != "p" {
			tr.SkippedReason = "not_partitioned"
			report.Tables = append(report.Tables, tr)
			continue
		}

		existing, err := listChildPartitions(ctx, pool, spec.Schema, spec.Table)
		if err != nil {
			errs = append(errs, fmt.Errorf("pgpartition: list partitions for %s.%s: %w", spec.Schema, spec.Table, err))
			continue
		}

		plan, err := PlanTable(spec, now, daysAhead, existing)
		if err != nil {
			errs = append(errs, err)
			continue
		}

		for _, stmt := range plan.CreateSQL {
			if _, execErr := pool.Exec(ctx, stmt); execErr != nil {
				errs = append(errs, fmt.Errorf("pgpartition: create partition on %s.%s: %w", spec.Schema, spec.Table, execErr))
				continue
			}
			tr.Created++
		}

		// Apply the tenant RLS policy to every child partition missing it —
		// including partitions created in a previous run whose propagation
		// failed then. This pass (not the create loop) owns propagation, so a
		// failed propagation never leaves a partition permanently without RLS.
		if spec.PropagateTenantRLS && parentHasRLS {
			missing, rlsErr := childPartitionsMissingRLS(ctx, pool, spec.Schema, spec.Table)
			if rlsErr != nil {
				errs = append(errs, fmt.Errorf("pgpartition: list RLS-missing partitions for %s.%s: %w", spec.Schema, spec.Table, rlsErr))
			} else {
				for _, child := range missing {
					policySQL := pgtx.TenantPolicySQL(spec.Schema, child)
					if _, execErr := pool.Exec(ctx, policySQL); execErr != nil {
						errs = append(errs, fmt.Errorf("pgpartition: propagate RLS on %s.%s: %w", spec.Schema, child, execErr))
					}
				}
			}
		}

		for _, stmt := range plan.ExpireSQL {
			if _, execErr := pool.Exec(ctx, stmt); execErr != nil {
				log.Warn("pgpartition: expire partition failed", "schema", spec.Schema, "table", spec.Table, "sql", stmt, "err", execErr)
				errs = append(errs, fmt.Errorf("pgpartition: expire partition on %s.%s: %w", spec.Schema, spec.Table, execErr))
				continue
			}
			tr.Expired++
		}
		report.Tables = append(report.Tables, tr)
	}

	return report, errors.Join(errs...)
}

// childPartitionsMissingRLS returns the child partitions of the table that
// either have RLS disabled (relrowsecurity = false) or lack the tenant_isolation
// policy. The policy name is fixed by pgtx (see pgtx/tenant.go).
func childPartitionsMissingRLS(ctx context.Context, pool *pgxpool.Pool, schema, table string) ([]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT child.relname
		FROM pg_inherits i
		JOIN pg_class parent ON parent.oid = i.inhparent
		JOIN pg_namespace pn ON pn.oid = parent.relnamespace
		JOIN pg_class child ON child.oid = i.inhrelid
		WHERE pn.nspname = $1 AND parent.relname = $2
		  AND (NOT child.relrowsecurity OR NOT EXISTS (
		      SELECT 1 FROM pg_policies p
		      WHERE p.schemaname = $1 AND p.tablename = child.relname
		        AND p.policyname = 'tenant_isolation'))
		ORDER BY child.relname
	`, schema, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

func listChildPartitions(ctx context.Context, pool *pgxpool.Pool, schema, table string) ([]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT child.relname
		FROM pg_inherits i
		JOIN pg_class parent ON parent.oid = i.inhparent
		JOIN pg_namespace pn ON pn.oid = parent.relnamespace
		JOIN pg_class child ON child.oid = i.inhrelid
		WHERE pn.nspname = $1 AND parent.relname = $2
		ORDER BY child.relname
	`, schema, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// NewModule registers an optional startup maintenance pass (when RunOnStart is true)
// and a periodic cluster-locked maintenance worker via appkit/job.Every.
func NewModule(opts Options) appkit.Module {
	return appkit.ModuleFunc("pgpartition", func(reg *appkit.Registry) error {
		if opts.Pool == nil || len(opts.Tables) == 0 {
			return nil
		}
		log := opts.Log
		if log == nil {
			log = slog.Default()
		}
		lockPool := opts.LockPool
		if lockPool == nil {
			lockPool = opts.Pool
		}
		interval := opts.Interval
		if interval <= 0 {
			interval = defaultInterval
		}
		lockName := cmp.Or(strings.TrimSpace(opts.LockName), defaultLockName)

		if opts.RunOnStart {
			reg.OnStart(appkit.StageWorker, func(ctx context.Context) error {
				err := job.WithLock(ctx, lockPool, lockName+".startup", func(runCtx context.Context) error {
					_, runErr := EnsurePartitions(runCtx, opts.Pool, opts)
					return runErr
				})
				if errors.Is(err, job.ErrLocked) {
					return nil
				}
				if err != nil {
					log.Warn("pgpartition: startup maintenance finished with warning", "err", err)
				}
				return nil
			})
		}

		reg.Worker("pgpartition-maintenance", job.Every(lockPool, job.Task{
			Name:     lockName,
			Interval: interval,
			Logger:   log,
			Run: func(ctx context.Context) error {
				_, err := EnsurePartitions(ctx, opts.Pool, opts)
				return err
			},
		}))
		return nil
	})
}
