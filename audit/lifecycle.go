package audit

import (
	"context"
	"fmt"
	"math"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/delegation"
	"github.com/forgeplex/appkit/internal/delivery"
	"github.com/forgeplex/appkit/internal/jobrun"
	"github.com/forgeplex/appkit/pgtx"
)

// Transition describes one generated action on an existing aggregate.
// Version is the observed version before the action.
type Transition struct {
	ID                    string
	Version               int64
	Action, Before, After string
}

// Advance applies a conditional update and its audit record in one statement.
// The storage adapter binds schema and table. The table owns a unique
// (tenant_id,id) key and lifecycle_state and lifecycle_version columns.
// Single-tenant installations store the empty tenant key.
func Advance(ctx context.Context, w *pgtx.Writer, schema, table string, t Transition) error {
	if err := pgtx.CheckWriter(ctx, w); err != nil {
		return err
	}
	if !validSchema.MatchString(schema) || !validSchema.MatchString(table) || len(schema) > 63 || len(table) > 63 ||
		t.ID == "" || t.Version < 0 || t.Version == math.MaxInt64 || t.Action == "" || t.Before == "" || t.After == "" || t.After == t.Before {
		return apperr.InvalidArgument("invalid lifecycle transition")
	}
	a, ok := appkit.ActorFrom(ctx)
	m := callctx.From(ctx)
	// A scheduled job or registered delivery can identify the audit source.
	// Neither can grant a principal, satisfy a permission check or repair an inconsistent actor.
	actor, runID := a.UserID, ""
	var event, topic string
	bound, valid := delegation.Current(ctx)
	var source *string
	if !ok && bound {
		var origin string
		actor, origin = delegation.AuditUser(ctx, schema)
		if origin != m.TenantID {
			source = &origin
		}
	} else if !ok {
		name, id := jobrun.Current(ctx)
		if name != "" {
			actor, runID = "job:"+name, id
		} else if r, live := delivery.Current(ctx); live {
			actor, event, topic = "consumer:"+r.Consumer, r.Event, r.Topic
		}
	}
	if actor == "" || m.RequestID == "" || (bound && !valid) || (ok && a.TenantID != m.TenantID && !valid) {
		return apperr.InvalidArgument("missing or inconsistent lifecycle identity")
	}
	if ok && valid && a.TenantID != m.TenantID {
		source = &a.TenantID // An empty source identifies a platform actor.
	}
	// Scalar subquery deliberately fails on a non-unique aggregate key so
	// even a malformed schema cannot update two records and log one event.
	q := `WITH changed AS (
 UPDATE "` + schema + `"."` + table + `" SET lifecycle_state=$1,lifecycle_version=lifecycle_version+1
 WHERE id=$2 AND tenant_id=$3 AND lifecycle_version=$4 AND lifecycle_state=$5
 RETURNING lifecycle_version
 )
 INSERT INTO "` + schema + `".audit_log(actor,action,entity,entity_id,before,after,meta)
 SELECT $6,$7,$8,$9,jsonb_build_object('state',$5::text,'version',$4::bigint),
 jsonb_build_object('state',$1::text,'version',(SELECT lifecycle_version FROM changed)),
 jsonb_strip_nulls(jsonb_build_object('tenant',$10::text,'actor_tenant',$15::text,'request',$11::text,'job_run',NULLIF($12::text,''),'event',NULLIF($13::text,''),'topic',NULLIF($14::text,'')))
 WHERE EXISTS(SELECT 1 FROM changed)`
	tag, err := w.Exec(ctx, q, t.After, t.ID, m.TenantID, t.Version, t.Before, actor, t.Action, table, t.ID, m.TenantID, m.RequestID, runID, event, topic, source)
	if err != nil {
		return fmt.Errorf("advance lifecycle: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return apperr.Conflict("lifecycle version or state changed")
	}
	return nil
}
