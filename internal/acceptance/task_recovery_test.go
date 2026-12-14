package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/job"
)

// A reservation waits for a cancellation signal. Its owner, not the scheduler,
// defines the compensating action, durable signal and external receipt.
// A fresh host must reconcile a lost acknowledgement without dispatching twice.
func TestCompensationRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	db := dbtest.Pool(t)
	schema := dbtest.Schema(t, db, "compensate", func(s string) string {
		return fmt.Sprintf(`
 CREATE TABLE %[1]s.reservations(id text PRIMARY KEY, cancelled boolean NOT NULL, revision bigint NOT NULL, task jsonb NOT NULL);
 CREATE TABLE %[1]s.releases(id text NOT NULL);`, s)
	})
	const key = "reservation-1"
	initial, err := json.Marshal(job.Execution{Key: key, Phase: job.Ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, "INSERT INTO "+schema+".reservations VALUES($1,false,0,$2)", key, initial); err != nil {
		t.Fatal(err)
	}
	load := func(ctx context.Context) (job.Execution, bool, error) {
		var raw []byte
		var due bool
		var revision int64
		err := db.QueryRow(ctx, "SELECT task,cancelled,revision FROM "+schema+".reservations WHERE id=$1", key).Scan(&raw, &due, &revision)
		var e job.Execution
		if err == nil {
			err = json.Unmarshal(raw, &e)
			if err == nil && (e.Revision != revision || e.Key != key) {
				return job.Execution{}, false, errors.New("task does not match stored revision or key")
			}
		}
		return e, due, err
	}
	// Each run constructs a new app and callbacks. The only shared record of
	// what happened is the database. The channels are test barriers.
	for _, stage := range []string{"waiting", "dispatched", "verified"} {
		var verified atomic.Int32
		reached := make(chan struct{}, 1)
		signal := func() {
			select {
			case reached <- struct{}{}:
			default:
			}
		}
		next := func(ctx context.Context) (*job.Work, error) {
			e, due, err := load(ctx)
			if err != nil {
				return nil, err
			}
			if !due || e.Phase == job.Complete {
				signal()
				return nil, nil
			}
			return &job.Work{Execution: e,
				Save: func(ctx context.Context, v job.Execution, rev int64) error {
					raw, err := json.Marshal(v)
					if err != nil {
						return err
					}
					tag, err := db.Exec(ctx, "UPDATE "+schema+".reservations SET task=$1,revision=$2 WHERE id=$3 AND revision=$4", raw, v.Revision, v.Key, rev)
					if err != nil {
						return err
					}
					if tag.RowsAffected() != 1 {
						return errors.New("stale task revision")
					}
					return nil
				},
				Dispatch: func(ctx context.Context, id string) job.Verdict {
					// Advance saves Ready -> Checking before calling Dispatch.
					// Read the committed row via the pool before recording any effect.
					// Cancelling below deliberately prevents the second (result) save.
					claim, cancelled, err := load(ctx)
					if err != nil || !cancelled || claim.Phase != job.Checking || claim.Revision != 1 || claim.Attempts != 1 || claim.Next.IsZero() {
						t.Errorf("claim before effect: %+v, cancelled=%t err=%v", claim, cancelled, err)
						signal()
						return job.Unknown
					}
					// Deliberately no uniqueness constraint. A duplicate effect must
					// remain observable even if the task is eventually completed.
					if _, err := db.Exec(ctx, "INSERT INTO "+schema+".releases VALUES($1)", id); err != nil {
						t.Error(err)
						return job.Unknown
					}
					if stage != "dispatched" || id != key {
						t.Errorf("unexpected dispatch while %s", stage)
					}
					signal()
					<-ctx.Done()
					return job.Unknown
				},
				Verify: func(ctx context.Context, id string) job.Verdict {
					if stage != "verified" || verified.Add(1) != 1 || id != key {
						t.Errorf("unexpected verification while %s", stage)
					}
					var found bool
					if err := db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM "+schema+".releases WHERE id=$1)", id).Scan(&found); err != nil {
						t.Error(err)
						return job.Unknown
					}
					if found {
						return job.Succeeded
					}
					return job.Unknown
				},
			}, nil
		}
		m := appkit.ModuleFunc("reservations", func(reg *appkit.Registry) error {
			return job.Register(reg, db, schema, 50*time.Millisecond, 2*time.Second, time.Second, 2, next)
		})
		h, err := appkit.New([]appkit.Module{m}, appkit.Headless(), appkit.SkipMigrations()).Start(ctx)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-reached:
		case <-ctx.Done():
		}
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = h.Shutdown(stopCtx)
		stopCancel()
		if err != nil || ctx.Err() != nil {
			t.Fatalf("%s shutdown: %v, context: %v", stage, err, ctx.Err())
		}
		e, _, err := load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var releases int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM "+schema+".releases").Scan(&releases); err != nil {
			t.Fatal(err)
		}
		switch stage {
		case "waiting":
			if e.Phase != job.Ready || e.Revision != 0 || releases != 0 {
				t.Fatal(stage, e, releases)
			}
			if _, err := db.Exec(ctx, "UPDATE "+schema+".reservations SET cancelled=true WHERE id=$1", key); err != nil {
				t.Fatal(err)
			}
		case "dispatched":
			if e.Phase != job.Checking || e.Revision != 1 || e.Next.IsZero() || releases != 1 {
				t.Fatal(stage, e, releases)
			}
		case "verified":
			if verified.Load() != 1 || e.Phase != job.Complete || e.Revision != 2 || e.Attempts != 1 || releases != 1 {
				t.Fatal(stage, e, releases)
			}
		}
	}
}
