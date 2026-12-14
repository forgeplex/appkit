package outbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/jackc/pgx/v5"
)

// FactStatus is distinct from delivery acknowledgement. A waiting fact can
// be durably received before its prerequisites exist.
type FactStatus string

const (
	Applied        FactStatus = "applied"
	AlreadyApplied FactStatus = "already_applied"
	Waiting        FactStatus = "waiting"
	Conflict       FactStatus = "conflict"
	Rejected       FactStatus = "rejected"
)

// Fact holds a domain-canonical claim, excluding delivery metadata.
type Fact struct {
	Consumer, Key string
	Evidence      []byte
}

// FactDecision separates domain evaluation from execution. Only Applied
// carries an effect; a pending or rejected fact cannot dispatch it.
type FactDecision struct {
	Status FactStatus
	Effect func(context.Context, *pgtx.Writer) error
}
type FactHandler func(Fact) (FactDecision, error)

// FactMigrationSQL installs durable business receipts separately from
// short-lived inbox receipts. Tenant domains install TenantScopeSQL first.
func FactMigrationSQL(schema string, tenant bool) string {
	mustSchema(schema)
	sql := `CREATE TABLE IF NOT EXISTS ` + ident(schema) + `.business_facts (
 tenant_id text NOT NULL, consumer text NOT NULL, fact_key text NOT NULL,
 evidence bytea NOT NULL, status text NOT NULL CHECK(status IN ('waiting','applied','rejected','conflict')),
 received_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(tenant_id,consumer,fact_key)
);
`
	if tenant {
		sql += pgtx.TenantPolicySQL(schema, "business_facts")
	}
	return sql
}

// ReceiveFact runs inside the existing Inbox transaction. The domain
// supplies a stable key and canonical evidence after validation.
func ReceiveFact(ctx context.Context, w *pgtx.Writer, schema string, f Fact, next FactHandler) (FactStatus, error) {
	if len(f.Evidence) == 0 || len(f.Evidence) > 1<<20 {
		return "", apperr.InvalidArgument("invalid fact evidence")
	}
	return processFact(ctx, w, schema, f, next)
}

// RecoverFact reloads evidence without requiring another external delivery.
func RecoverFact(ctx context.Context, w *pgtx.Writer, schema, consumer, key string, next FactHandler) (FactStatus, error) {
	return processFact(ctx, w, schema, Fact{Consumer: consumer, Key: key}, next)
}

func processFact(ctx context.Context, w *pgtx.Writer, schema string, f Fact, next FactHandler) (FactStatus, error) {
	if err := pgtx.CheckWriter(ctx, w); err != nil {
		return "", err
	}
	if f.Consumer == "" || f.Key == "" || next == nil {
		return "", apperr.InvalidArgument("invalid fact")
	}
	mustSchema(schema)
	table := ident(schema) + ".business_facts"
	tenant := callctx.From(ctx).TenantID
	if f.Evidence != nil {
		_, err := w.Exec(ctx, "INSERT INTO "+table+" (tenant_id,consumer,fact_key,evidence,status) VALUES ($1,$2,$3,$4,'waiting') ON CONFLICT (tenant_id,consumer,fact_key) DO NOTHING", tenant, f.Consumer, f.Key, f.Evidence)
		if err != nil {
			return "", err
		}
	}
	const where = " WHERE tenant_id=$1 AND consumer=$2 AND fact_key=$3"
	var status string
	var saved []byte
	err := w.QueryRow(ctx, "SELECT status,evidence FROM "+table+where+" FOR UPDATE", tenant, f.Consumer, f.Key).Scan(&status, &saved)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("fact unavailable: %w", err)
	}
	if err != nil {
		return "", err
	}
	if f.Evidence != nil && !bytes.Equal(f.Evidence, saved) {
		return Conflict, nil
	}
	switch FactStatus(status) {
	case Applied:
		return AlreadyApplied, nil
	case Rejected, Conflict:
		return FactStatus(status), nil
	case Waiting:
	default:
		return "", fmt.Errorf("invalid stored fact status")
	}
	f.Evidence = saved
	decision, err := next(f)
	if err != nil {
		return "", err
	}
	result := decision.Status
	if (result == Applied) != (decision.Effect != nil) {
		return "", fmt.Errorf("fact effect and status disagree")
	}
	switch result {
	case Waiting:
		return Waiting, nil
	case Applied:
		if err := decision.Effect(ctx, w); err != nil {
			return "", err
		}
	case Rejected, Conflict:
	default:
		return "", fmt.Errorf("invalid fact decision")
	}
	tag, err := w.Exec(ctx, "UPDATE "+table+" SET status=$4,updated_at=now()"+where, tenant, f.Consumer, f.Key, string(result))
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() != 1 {
		return "", apperr.Conflict("fact changed during processing")
	}
	return result, nil
}
