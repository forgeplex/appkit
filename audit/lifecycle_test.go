package audit_test

import (
	"context"
	"errors"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgtx"
)

func TestLifecycleRace(t *testing.T) {
	pool := dbtest.Pool(t)
	s := dbtest.Schema(t, pool, "state_t", audit.MigrationSQL)
	ctx := appkit.WithActor(callctx.With(t.Context(), callctx.Meta{TenantID: "a", RequestID: "request"}), appkit.Actor{UserID: "subject", TenantID: "a"})
	if _, err := pool.Exec(ctx, `CREATE TABLE "`+s+`".items(tenant_id text,id text,lifecycle_state text,lifecycle_version bigint,PRIMARY KEY(tenant_id,id));
 INSERT INTO "`+s+`".items VALUES('a','1','Open',0),('b','1','Open',0)`); err != nil {
		t.Fatal(err)
	}
	tx := pgtx.New(pool)
	step := audit.Transition{ID: "1", Action: "Finish", Before: "Open", After: "Done"}
	rollback := errors.New("rollback")
	run := func(stop error) error {
		return tx.Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
			if err := audit.Advance(tc, w, s, "items", step); err != nil {
				return err
			}
			return stop
		})
	}
	if err := run(rollback); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if err := tx.Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error { return audit.Advance(ctx, w, s, "items", step) }); !errors.Is(err, pgtx.ErrWriterScope) {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE "`+s+`".audit_log ADD CONSTRAINT reject_history CHECK(action <> 'Finish')`); err != nil {
		t.Fatal(err)
	}
	if err := run(nil); err == nil {
		t.Fatal("audit failure committed")
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE "`+s+`".audit_log DROP CONSTRAINT reject_history`); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- run(nil) }()
	}
	var success, conflict int
	for range 2 {
		err := <-results
		if err == nil {
			success++
		} else if apperr.Is(err, apperr.CodeConflict) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal(success, conflict)
	}
	var ok bool
	if err := pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM "`+s+`".audit_log)=1 AND
 EXISTS(SELECT 1 FROM "`+s+`".audit_log WHERE actor='subject' AND action='Finish' AND entity='items' AND entity_id='1' AND at IS NOT NULL AND meta->>'tenant'='a' AND meta->>'request'='request' AND before->>'state'='Open' AND after->>'state'='Done' AND before->>'version'='0' AND after->>'version'='1') AND
 EXISTS(SELECT 1 FROM "`+s+`".items WHERE tenant_id='a' AND lifecycle_state='Done' AND lifecycle_version=1) AND
 EXISTS(SELECT 1 FROM "`+s+`".items WHERE tenant_id='b' AND lifecycle_state='Open' AND lifecycle_version=0)`).Scan(&ok); err != nil || !ok {
		t.Fatal(err, ok)
	}
}
