package audit_test

import (
	"context"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
)

func TestDeliveryTransitionAttribution(t *testing.T) {
	pool := dbtest.Pool(t)
	schema := dbtest.Schema(t, pool, "deliveries", audit.MigrationSQL)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := pool.Exec(ctx, `CREATE TABLE "`+schema+`".items(tenant_id text,id text,lifecycle_state text,lifecycle_version bigint,PRIMARY KEY(tenant_id,id));
 INSERT INTO "`+schema+`".items VALUES ('t','direct','Open',0),('t','local','Open',0),('t','deny','Open',0),('other','deny','Open',0)`); err != nil {
		t.Fatal(err)
	}
	write := func(c context.Context, id string) error {
		return pgtx.NewTenant(pool).Atomic(c, func(tc context.Context, w *pgtx.Writer) error {
			return audit.Advance(tc, w, schema, "items", audit.Transition{ID: id, Action: "Finish", Before: "Open", After: "Done"})
		})
	}
	deny := func(c context.Context) {
		t.Helper()
		if err := write(c, "deny"); !apperr.Is(err, apperr.CodeInvalidArgument) {
			t.Fatalf("unexpected attribution %v", err)
		}
	}
	type privateKey struct{}
	meta := callctx.Meta{TenantID: "t", RequestID: "request", Caller: "consumer:orders"}
	bare := callctx.With(ctx, meta)
	deny(bare)
	var detached context.Context
	handler := func(c context.Context, e appkit.Event) error {
		c = callctx.With(c, meta)
		if e.ID != "one" {
			deny(c)
			return nil
		}
		detached = context.WithoutCancel(c)
		deny(contract.Firewall(c))
		deny(callctx.With(c, callctx.Meta{TenantID: "other", RequestID: meta.RequestID}))
		deny(callctx.With(c, callctx.Meta{TenantID: "t", RequestID: "unrelated"}))
		deny(appkit.WithActor(c, appkit.Actor{TenantID: "other", UserID: "mismatch"}))
		deny(appkit.WithAuthPrincipal(c, appkit.AuthPrincipal{}))
		deny(appkit.WithAuthPrincipal(c, appkit.AuthPrincipal{Scheme: "user", SubjectID: "alice", TenantID: "t"}))
		deny(appkit.WithServicePrincipal(c, appkit.ServicePrincipal{Subject: "service", TenantID: "t"}))
		deny(appkit.WithServicePrincipal(c, appkit.ServicePrincipal{}))
		if err := write(c, "direct"); err != nil {
			return err
		}
		var after context.Context
		_, err := contract.Call(context.WithValue(c, privateKey{}, true), "inventory", "Finish", time.Second, func(bound context.Context) (int, error) {
			after = context.WithoutCancel(bound)
			if bound.Value(privateKey{}) != nil {
				t.Fatal("caller value crossed contract")
			}
			if _, ok := appkit.ActorFrom(bound); ok {
				t.Fatal("consumer acquired user authority")
			}
			if _, ok := appkit.ServicePrincipalFrom(bound); ok {
				t.Fatal("consumer acquired service authority")
			}
			_, e := contract.Call(bound, "third", "Next", time.Second, func(inner context.Context) (int, error) { deny(inner); return 0, nil })
			if e != nil {
				return 0, e
			}
			return 0, write(bound, "local")
		})
		if err != nil {
			return err
		}
		deny(after)
		return nil
	}
	bus := outbox.NewDirectBus()
	mod := appkit.ModuleFunc("orders", func(r *appkit.Registry) error {
		r.NamedConsumer("projection", "changed", handler)
		r.Consumer("other", handler)
		return nil
	})
	app := appkit.New([]appkit.Module{mod}, appkit.Bus(bus), appkit.Headless())
	running, err := app.Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer running.Shutdown(context.Background())
	event := appkit.Event{ID: "one", Topic: "changed", Meta: callctx.ToMap(meta, nil)}
	if err = bus.Publish(ctx, event); err != nil {
		t.Fatal(err)
	}
	if detached == nil {
		t.Fatal("callback missing")
	}
	deny(detached)
	for _, bad := range []appkit.Event{
		{ID: "two", Topic: "other", Meta: map[string]string{callctx.KeyRequestID: "request"}},
		{ID: "three", Topic: "other", Meta: map[string]string{callctx.KeyTenantID: "other", callctx.KeyRequestID: "request"}},
		{ID: "four", Topic: "other", Meta: event.Meta, OmitTenant: true},
		{Topic: "other", Meta: event.Meta},
	} {
		if err := bus.Publish(ctx, bad); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	if err := pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM "`+schema+`".audit_log)=2 AND
 (SELECT count(*) FROM "`+schema+`".audit_log WHERE actor='consumer:orders:projection' AND meta->>'event'='one' AND meta->>'topic'='changed' AND meta->>'tenant'='t' AND meta->>'request'='request' AND NOT meta?'job_run')=2 AND
 (SELECT count(*) FROM "`+schema+`".items WHERE id='deny' AND lifecycle_state='Open')=2`).Scan(&ok); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
