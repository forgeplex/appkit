package retention

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/forgeplex/appkit/internal/metrics"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type counts struct{ picked, archived, removed int64 }

// Cycle runs under job.Every's schema lock. The control row also rate limits
// successive ticks on different replicas and serializes pause with each batch.
func Cycle(ctx context.Context, pool *pgxpool.Pool, schema string, p Policy) error {
	if err := p.Validate(schema); err != nil {
		return err
	}
	var failures []error
	for _, c := range p.classes() {
		if c.days == 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := batch(ctx, pool, schema, p, c)
		if err != nil {
			failures = append(failures, fmt.Errorf("retention %s.%s: %w", schema, c.name, err))
			metrics.Retention(ctx, c.name, "batch", 0, err)
			continue
		}
		if n.archived > 0 {
			metrics.Retention(ctx, c.name, "archive", n.archived, nil)
		}
		if n.removed > 0 {
			metrics.Retention(ctx, c.name, "remove", n.removed, nil)
		}
	}
	return errors.Join(failures...)
}

func batch(ctx context.Context, pool *pgxpool.Pool, schema string, p Policy, c class) (counts, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s := pgx.Identifier{schema}.Sanitize()
	var n counts
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout='250ms'; SET LOCAL statement_timeout='3s'; SET LOCAL TIME ZONE 'UTC'`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `WITH eligible AS MATERIALIZED (
			SELECT kind FROM `+s+`.retention_control
			WHERE kind=$1 AND approved=$2 AND next_at<=clock_timestamp()
			FOR UPDATE SKIP LOCKED)
			UPDATE `+s+`.retention_control SET next_at=clock_timestamp()+interval '1 minute'
			WHERE kind IN (SELECT kind FROM eligible)`, c.name, p.Digest(schema))
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if c.name == "audit" {
			if err := guardArchive(ctx, tx, s); err != nil {
				return err
			}
			err := tx.QueryRow(ctx, auditQuery(s, c), c.days, p.limit()).Scan(&n.picked, &n.archived, &n.removed)
			if err != nil {
				return err
			}
			if n.picked != n.archived+n.removed {
				return errors.New("审计归档不完整或无法恢复，批次已取消")
			}
			return nil
		}
		// tableoid disambiguates identical physical row positions in children.
		sql := `WITH chosen AS MATERIALIZED (SELECT tableoid,ctid ` + c.candidates(s) + ` FOR UPDATE SKIP LOCKED)
			DELETE FROM ` + s + "." + c.table + ` t USING chosen r
			WHERE t.tableoid=r.tableoid AND t.ctid=r.ctid`
		tag, err = tx.Exec(ctx, sql, c.days, p.limit())
		n.removed = tag.RowsAffected()
		return err
	})
	return n, err
}

func (c class) candidates(s string) string {
	return " FROM " + s + "." + c.table + " t WHERE " + c.stamp + ` < transaction_timestamp()-$1::int*interval '24 hours' AND ` +
		c.condition + " ORDER BY " + c.order + " LIMIT $2"
}

// No source removal on the first pass. The prior archive must already be
// committed, checksum-valid, equal to the locked row and round-trip through
// the actual row type. Any mismatch aborts the whole audit batch.
func auditQuery(s string, c class) string {
	return `WITH chosen AS MATERIALIZED (
		SELECT tableoid,ctid,id::text AS ref,to_jsonb(t) AS doc ` + c.candidates(s) + ` FOR UPDATE SKIP LOCKED
	), checked AS MATERIALIZED (
		SELECT r.*, l.reference IS NULL AS fresh,
			l.content=r.doc AND l.checksum=sha256(convert_to(l.content::text,'UTF8')) AND
			to_jsonb(jsonb_populate_record(NULL::` + s + `.audit_log,l.content))=r.doc AS verified
		FROM chosen r LEFT JOIN ` + s + `.retention_log l ON l.kind='audit' AND l.reference=r.ref
	), saved AS (
		INSERT INTO ` + s + `.retention_log(kind,reference,reason,content,checksum)
		SELECT 'audit',ref,'retention.archive',doc,sha256(convert_to(doc::text,'UTF8'))
		FROM checked WHERE fresh RETURNING 1
	), removed AS (
		DELETE FROM ` + s + `.audit_log t USING checked r
		WHERE t.tableoid=r.tableoid AND t.ctid=r.ctid AND NOT r.fresh AND r.verified RETURNING 1
	) SELECT (SELECT count(*) FROM chosen),(SELECT count(*) FROM saved),(SELECT count(*) FROM removed)`
}

// The database owner is a separate trust boundary. A worker able to alter or
// truncate its evidence must never use that evidence to authorize deletion.
func guardArchive(ctx context.Context, tx pgx.Tx, s string) error {
	var safe bool
	err := tx.QueryRow(ctx, `SELECT NOT pg_has_role(c.relowner,'MEMBER')
		AND NOT has_table_privilege(c.oid,'UPDATE,DELETE,TRUNCATE,TRIGGER')
		AND NOT has_any_column_privilege(c.oid,'UPDATE')
		AND EXISTS(SELECT FROM pg_trigger WHERE tgrelid=c.oid AND tgname='appkit_keep_retention_log'
			AND tgenabled IN ('O','A') AND (tgtype & 58)=58)
		FROM pg_class c WHERE c.oid=to_regclass($1) AND c.relkind='r'`, s+".retention_log").Scan(&safe)
	if err != nil {
		return err
	}
	if !safe {
		return errors.New("需要独立的只追加归档，应用角色不得拥有或修改归档")
	}
	return nil
}
