package pgtx_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/job"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/tx"
)

func TestScheduledTenantBatch(t *testing.T) {
	pool := testRole(t, dbtest.Pool(t), "batchjob")
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	deny := func(c context.Context) {
		t.Helper()
		called := false
		err := pgtx.ScheduledTenantBatch(c, pool, func(context.Context) error { called = true; return nil })
		if called || !errors.Is(err, pgtx.ErrWriterScope) {
			t.Fatalf("invalid batch ran: %v %v", called, err)
		}
	}
	deny(tx.WithReadAllTenants(ctx))
	var detached context.Context
	parent, cancel := context.WithCancel(ctx)
	defer cancel()
	task := job.Every(pool, job.Task{Name: "batch." + pool.Config().ConnConfig.User, Interval: time.Millisecond, Run: func(c context.Context) error {
		defer cancel()
		detached = context.WithoutCancel(c)
		deny(callctx.With(c, callctx.Meta{TenantID: "user"}))
		var writes int
		err := pgtx.ScheduledTenantBatch(c, pool, func(outer context.Context) error {
			deny(outer)
			if !tx.ReadsAllTenants(outer) || callctx.From(outer).TenantID != "" {
				t.Fatal("invalid scan")
			}
			approved := func(_ context.Context, target string) error {
				if target != "a" {
					return errors.New("target not selected")
				}
				return nil
			}
			for _, id := range []string{"a", "b"} {
				err := pgtx.WithinTenantBatch(outer, pool, id, approved, func(child context.Context) error {
					if tx.ReadsAllTenants(child) || callctx.From(child).TenantID != "a" {
						t.Fatal("wrong child")
					}
					writes++
					_, err := pgtx.Bound(child, pool).Exec(child, "CREATE TEMP TABLE batch_rollback (id int) ON COMMIT PRESERVE ROWS")
					return err
				})
				if id == "a" && err != nil {
					t.Fatal(err)
				}
				if id == "b" && err == nil {
					t.Fatal("unapproved tenant accepted")
				}
			}
			// A rejected target must invalidate the batch even if its error was ignored.
			return nil
		})
		if !errors.Is(err, pgtx.ErrWriterScope) || writes != 1 {
			t.Fatal(err, writes)
		}
		if err := pgtx.ScheduledTenantBatch(c, pool, func(tc context.Context) error {
			var count int
			err := pgtx.Bound(tc, pool).QueryRow(tc, "SELECT count(*) FROM pg_class WHERE relname='batch_rollback' AND relowner=current_user::regrole").Scan(&count)
			if count != 0 {
				t.Fatal("rejected batch committed")
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return nil
	}})
	if err := task(parent); !errors.Is(err, context.Canceled) || detached == nil {
		t.Fatal(err)
	}
	deny(detached)
}
