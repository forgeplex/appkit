package audit_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/job"
	"github.com/forgeplex/appkit/pgtx"
)

func TestScheduledTransitionAttribution(t *testing.T) {
	pool := dbtest.Pool(t)
	schema := dbtest.Schema(t, pool, "scheduled", audit.MigrationSQL)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `CREATE TABLE "`+schema+`".items(tenant_id text,id text,lifecycle_state text,lifecycle_version bigint,PRIMARY KEY(tenant_id,id));
 INSERT INTO "`+schema+`".items VALUES ('t','a','Open',0),('t','b','Open',0),('t','c','Open',0),('other','a','Open',0)`); err != nil {
		t.Fatal(err)
	}
	meta := callctx.Meta{RequestID: "attempt", TenantID: "t", Caller: schema}
	write := func(c context.Context, id string) error {
		return pgtx.NewTenant(pool).Atomic(c, func(tc context.Context, w *pgtx.Writer) error {
			return audit.Advance(tc, w, schema, "items", audit.Transition{ID: id, Action: "Finish", Before: "Open", After: "Done"})
		})
	}
	deny := func(c context.Context) {
		t.Helper()
		if err := write(c, "c"); !apperr.Is(err, apperr.CodeInvalidArgument) {
			t.Fatalf("unexpected attribution: %v", err)
		}
	}
	bare := callctx.With(ctx, meta)
	deny(bare)
	if err := job.WithLock(bare, pool, schema, func(c context.Context) error { deny(c); return nil }); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		var detached context.Context
		parent, stop := context.WithCancel(ctx)
		run := job.Every(pool, job.Task{Name: schema, Interval: time.Millisecond, Run: func(c context.Context) error {
			defer stop()
			if _, ok := appkit.ActorFrom(c); ok {
				t.Fatal("scheduled job acquired user authority")
			}
			deny(callctx.With(c, callctx.Meta{TenantID: "t"}))
			c = callctx.With(c, meta)
			deny(contract.Firewall(c))
			deny(appkit.WithActor(c, appkit.Actor{UserID: "user", TenantID: "other"}))
			detached = context.WithoutCancel(c)
			if id == "b" {
				for _, invalid := range []context.Context{
					detached,
					callctx.With(c, callctx.Meta{TenantID: "t"}),
					appkit.WithActor(c, appkit.Actor{TenantID: "t", UserID: "user"}),
				} {
					_, err := contract.Call(invalid, "inventory", "finish", time.Second, func(recipient context.Context) (struct{}, error) {
						// Supplying the expected metadata after the call cannot restore a missing source.
						deny(callctx.With(recipient, meta))
						return struct{}{}, nil
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				var retained context.Context
				_, err := contract.Call(c, "inventory", "finish", time.Second, func(recipient context.Context) (struct{}, error) {
					retained = context.WithoutCancel(recipient)
					if _, ok := appkit.ActorFrom(recipient); ok {
						t.Fatal("job attribution granted an actor")
					}
					deny(callctx.Merge(recipient, callctx.Meta{RequestID: "other"}))
					deny(callctx.Merge(recipient, callctx.Meta{TenantID: "other"}))
					if _, err := contract.Call(recipient, "other", "nested", time.Second, func(next context.Context) (struct{}, error) {
						deny(next)
						return struct{}{}, nil
					}); err != nil {
						t.Fatal(err)
					}
					return struct{}{}, write(recipient, id)
				})
				if err != nil {
					t.Fatal(err)
				}
				deny(retained)
				return nil
			}
			if err := write(c, id); err != nil {
				t.Fatal(err)
			}
			return nil
		}})
		err := run(parent)
		stop()
		if !errors.Is(err, context.Canceled) || detached == nil {
			t.Fatal(err)
		}
		deny(detached)
	}
	var ok bool
	if err := pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM "`+schema+`".audit_log)=2 AND
 (SELECT count(DISTINCT meta->>'job_run') FROM "`+schema+`".audit_log
 WHERE actor=$1 AND meta->>'tenant'='t' AND meta->>'request'='attempt')=2 AND
 (SELECT count(*) FROM "`+schema+`".items WHERE lifecycle_state='Open' AND (tenant_id='other' OR id='c'))=2`, "job:"+schema).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}
