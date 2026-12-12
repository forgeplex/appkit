package retention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/forgeplex/appkit/internal/metrics"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Preview struct {
	Schema string `json:"schema"`
	Digest string `json:"digest"`
	Batch  int    `json:"batch"`
	Items  []Item `json:"items"`
}

type Item struct {
	Kind       string `json:"kind"`
	Days       int    `json:"days"`
	State      string `json:"state"`
	Candidates int    `json:"candidates"`
}

// Inspect counts at most one batch per enabled class in a read-only snapshot.
// The count is a ceiling for this snapshot, never permission to delete.
func Inspect(ctx context.Context, pool *pgxpool.Pool, schema string, p Policy) (Preview, error) {
	if err := p.Validate(schema); err != nil {
		return Preview{}, err
	}
	s := pgx.Identifier{schema}.Sanitize()
	out := Preview{Schema: schema, Digest: p.Digest(schema), Batch: p.limit()}
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		for _, c := range p.classes() {
			item := Item{Kind: c.name, Days: c.days, State: "paused"}
			var digest *string
			if err := tx.QueryRow(ctx, `SELECT approved FROM `+s+`.retention_control WHERE kind=$1`, c.name).Scan(&digest); err != nil {
				return err
			}
			switch {
			case digest != nil && *digest != out.Digest:
				item.State = "different-policy"
			case c.days == 0:
				item.State = "keep"
			case digest != nil:
				item.State = "active"
			}
			if c.days > 0 {
				if err := tx.QueryRow(ctx, "SELECT count(*) FROM (SELECT 1"+c.candidates(s)+") r", c.days, out.Batch).Scan(&item.Candidates); err != nil {
					return err
				}
			}
			out.Items = append(out.Items, item)
		}
		return nil
	})
	return out, err
}

func validateReason(reason string) error {
	if strings.TrimSpace(reason) == "" || utf8.RuneCountInString(reason) > 512 {
		return errors.New("须填写 1 至 512 字的处置依据")
	}
	return nil
}

// SetApproval uses an empty digest to pause. It never overrides another active
// policy. Control changes and their evidence commit together.
func SetApproval(ctx context.Context, pool *pgxpool.Pool, schema string, p Policy, digest, reason string) error {
	if err := p.Validate(schema); err != nil {
		return err
	}
	if err := validateReason(reason); err != nil {
		return err
	}
	action := "pause"
	if digest != "" {
		if digest != p.Digest(schema) {
			return errors.New("审批摘要和当前策略不匹配，请重新预览")
		}
		action = "resume"
	}
	s := pgx.Identifier{schema}.Sanitize()
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout='5s'"); err != nil {
			return err
		}
		// Take all classes in a stable order. Only the scheduler can move the
		// rate limit forward; repeated approvals do not reset it.
		rows, err := tx.Query(ctx, "SELECT kind,approved FROM "+s+".retention_control ORDER BY kind FOR UPDATE")
		if err != nil {
			return err
		}
		before := map[string]string{}
		for rows.Next() {
			var name string
			var old *string
			if err := rows.Scan(&name, &old); err != nil {
				rows.Close()
				return err
			}
			before[name] = ""
			if old != nil {
				before[name] = *old
				if digest != "" && *old != digest {
					rows.Close()
					return errors.New("请先暂停旧策略")
				}
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(before) != len(p.classes()) {
			return errors.New("保留控制记录不完整")
		}
		changed := false
		for _, c := range p.classes() {
			old, ok := before[c.name]
			if !ok {
				return errors.New("保留类别缺失")
			}
			changed = changed || old != digest
		}
		if !changed {
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE "+s+".retention_control SET approved=NULLIF($1::text,'')", digest); err != nil {
			return err
		}
		doc, err := json.Marshal(map[string]any{"action": action, "previous": before, "approved": digest})
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO `+s+`.retention_log(kind,reference,reason,content,checksum)
			VALUES ('control',$1,$2,$3::jsonb,sha256(convert_to($3::jsonb::text,'UTF8')))`, uuid.NewString(), reason, doc)
		return err
	})
}

// Dispose moves a single unresolved dead letter into the append-only ledger.
// Failure to record evidence rolls the move back. A retry of a committed
// disposition changes nothing and cannot re-publish the event.
func Dispose(ctx context.Context, pool *pgxpool.Pool, schema, id, reason string) (bool, error) {
	if !schemaName.MatchString(schema) {
		return false, errors.New("schema 无效")
	}
	event, err := uuid.Parse(id)
	if err != nil {
		return false, errors.New("需要单个有效的死信 ID")
	}
	if err := validateReason(reason); err != nil {
		return false, err
	}
	s := pgx.Identifier{schema}.Sanitize()
	var moved int64
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL TIME ZONE 'UTC'"); err != nil {
			return err
		}
		var enabled bool
		if err := tx.QueryRow(ctx, "SELECT approved IS NOT NULL FROM "+s+".retention_control WHERE kind='outbox' FOR SHARE").Scan(&enabled); err != nil {
			return err
		}
		if !enabled {
			return errors.New("保留策略已暂停，禁止最终处置")
		}
		tag, err := tx.Exec(ctx, `INSERT INTO `+s+`.retention_log(kind,reference,reason,content,checksum)
		SELECT 'dead_letter',id::text,$2,to_jsonb(t),sha256(convert_to(to_jsonb(t)::text,'UTF8'))
		FROM `+s+`.outbox t WHERE id=$1 AND failed_at IS NOT NULL AND published_at IS NULL
		AND claimed_until IS NULL AND claim_token IS NULL FOR UPDATE`, event, reason)
		if err != nil {
			return err
		}
		moved = tag.RowsAffected()
		if moved == 0 {
			return nil
		}
		var raw json.RawMessage
		if err := verifyCopy(ctx, tx, s, "dead_letter", event.String(), &raw); err != nil {
			return err
		}
		deleted, err := tx.Exec(ctx, `DELETE FROM `+s+`.outbox t USING `+s+`.retention_log l
			WHERE t.id=$1 AND l.kind='dead_letter' AND l.reference=t.id::text AND l.reason=$2
			AND l.actor=session_user AND l.content=to_jsonb(t)`, event, reason)
		if err != nil {
			return err
		}
		if deleted.RowsAffected() != 1 {
			return errors.New("归档与死信不一致，已取消处置")
		}
		return nil
	})
	metrics.Retention(ctx, "dead_letter", "dispose", moved, err)
	return err == nil && moved == 1, err
}

// Restore is read-only; it returns a checked copy without publishing an event,
// issuing an application write or overwriting an original record.
func Restore(ctx context.Context, pool *pgxpool.Pool, schema, kind, key string) (json.RawMessage, error) {
	if !schemaName.MatchString(schema) || key == "" || (kind != "audit" && kind != "dead_letter" && kind != "control") {
		return nil, errors.New("需要有效 schema、记录类别及引用")
	}
	s := pgx.Identifier{schema}.Sanitize()
	var raw json.RawMessage
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL TIME ZONE 'UTC'"); err != nil {
			return err
		}
		return verifyCopy(ctx, tx, s, kind, key, &raw)
	})
	metrics.Retention(ctx, kind, "restore", 1, err)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func verifyCopy(ctx context.Context, tx pgx.Tx, s, kind, key string, raw *json.RawMessage) error {
	typed := "true"
	if kind == "audit" {
		typed = "to_jsonb(jsonb_populate_record(NULL::" + s + ".audit_log,l.content))=l.content AND l.content->>'id'=l.reference"
	}
	if kind == "dead_letter" {
		typed = "to_jsonb(jsonb_populate_record(NULL::" + s + ".outbox,l.content))=l.content AND l.content->>'id'=l.reference"
	}
	var good bool
	if err := tx.QueryRow(ctx, `SELECT to_jsonb(l)-'checksum',coalesce(l.checksum=sha256(convert_to(l.content::text,'UTF8')) AND `+typed+`,false)
			FROM `+s+`.retention_log l WHERE kind=$1 AND reference=$2`, kind, key).Scan(raw, &good); err != nil {
		return err
	}
	if !good {
		return fmt.Errorf("retention: %s 归档完整性或恢复校验未通过", kind)
	}
	return nil
}
