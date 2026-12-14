package acceptance

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
)

// Anonymous fixture. No external requests, real balances or provider SDKs.
func TestFactRecovery(t *testing.T) {
	pool := dbtest.Pool(t)
	s := dbtest.Schema(t, pool, "recovery", func(name string) string {
		return outbox.FactMigrationSQL(name, false) + outbox.MigrationSQL(name) + audit.MigrationSQL(name)
	})
	ctx := t.Context()
	if _, err := pool.Exec(ctx, fmt.Sprintf(`
 CREATE TABLE %[1]s.orders(id text PRIMARY KEY, status text, available int, frozen int, returned int);
 CREATE TABLE %[1]s.submissions(id text PRIMARY KEY, original_id text UNIQUE);
 CREATE TABLE %[1]s.ledger(effect text PRIMARY KEY, amount int);
 INSERT INTO %[1]s.orders VALUES('p','approved',1000,0,0);`, s)); err != nil {
		t.Fatal(err)
	}
	// Persist the original submission before simulating a timeout.
	if err := pgtx.New(pool).Atomic(ctx, func(c context.Context, w *pgtx.Writer) error {
		if _, e := w.Exec(c, "UPDATE "+s+".orders SET status='submitted',available=available-100,frozen=100 WHERE id='p' AND status='approved'"); e != nil {
			return e
		}
		_, e := w.Exec(c, "INSERT INTO "+s+".submissions VALUES ('attempt','p')")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE "+s+".orders SET status='submission_unknown' WHERE id='p'"); err != nil {
		t.Fatal(err)
	}
	assert := func(status string, available, frozen, returned, effects int) {
		t.Helper()
		var ok bool
		err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT status=$1 AND available=$2 AND frozen=$3 AND returned=$4
 AND (SELECT count(*) FROM %[1]s.submissions WHERE original_id='p')=1
 AND (SELECT count(*) FROM %[1]s.ledger)=$5
 AND (SELECT coalesce(sum(amount),0) FROM %[1]s.ledger)=available+frozen-1000
 AND (SELECT count(*) FROM %[1]s.audit_log)=$5
 AND (SELECT count(*) FROM %[1]s.outbox)=$5 FROM %[1]s.orders WHERE id='p'`, s), status, available, frozen, returned, int64(effects)).Scan(&ok)
		if err != nil || !ok {
			t.Fatalf("status=%s expected %d/%d/%d and %d effects: %v", status, available, frozen, returned, effects, err)
		}
	}
	assert("submission_unknown", 900, 100, 0, 0)
	crash := errors.New("process interrupted")
	submit := func(key, evidence string, interrupt bool) (outbox.FactStatus, error) {
		var result outbox.FactStatus
		err := pgtx.New(pool).Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
			var status string
			var returned int
			if e := w.QueryRow(tc, "SELECT status,returned FROM "+s+".orders WHERE id='p' FOR UPDATE").Scan(&status, &returned); e != nil {
				return e
			}
			decide := func(f outbox.Fact) (outbox.FactDecision, error) {
				amount, e := strconv.Atoi(string(f.Evidence))
				if e != nil || amount <= 0 || amount > 100 {
					return outbox.FactDecision{Status: outbox.Rejected}, nil
				}
				debit := f.Key == "submission:p"
				if debit {
					if status != "submission_unknown" || amount != 100 {
						return outbox.FactDecision{Status: outbox.Conflict}, nil
					}
					amount = -amount
				} else {
					if status != "succeeded" {
						return outbox.FactDecision{Status: outbox.Waiting}, nil
					}
					if returned+amount > 100 {
						return outbox.FactDecision{Status: outbox.Rejected}, nil
					}
				}
				return outbox.FactDecision{Status: outbox.Applied, Effect: func(c context.Context, db *pgtx.Writer) error {
					if _, e := db.Exec(c, "INSERT INTO "+s+".ledger VALUES ($1,$2)", f.Key, amount); e != nil {
						return e
					}
					if interrupt {
						return crash
					}
					var err error
					if debit {
						_, err = db.Exec(c, "UPDATE "+s+".orders SET status='succeeded',frozen=0 WHERE id='p'")
					} else {
						_, err = db.Exec(c, "UPDATE "+s+".orders SET returned=returned+$1,available=available+$1 WHERE id='p'", amount)
					}
					if err != nil {
						return err
					}
					if err = audit.Record(c, db, s, audit.Entry{Actor: "fixture", Action: f.Key, Entity: "order", EntityID: "p", Meta: amount}); err != nil {
						return err
					}
					return outbox.Publish(c, db, s, appkit.Event{Topic: "effect.recorded", Payload: []byte("{}")})
				}}, nil
			}
			var err error
			if evidence == "" {
				result, err = outbox.RecoverFact(tc, w, s, "fixture", key, decide)
			} else {
				result, err = outbox.ReceiveFact(tc, w, s, outbox.Fact{Consumer: "fixture", Key: key, Evidence: []byte(evidence)}, decide)
			}
			return err
		})
		return result, err
	}
	expect := func(key, evidence string, want outbox.FactStatus) {
		t.Helper()
		if got, err := submit(key, evidence, false); err != nil || got != want {
			t.Fatalf("%s: %s %v", key, got, err)
		}
	}
	expect("return:a", "40", outbox.Waiting)
	if _, err := submit("submission:p", "100", true); !errors.Is(err, crash) {
		t.Fatal(err)
	}
	assert("submission_unknown", 900, 100, 0, 0)
	expect("submission:p", "100", outbox.Applied)
	expect("submission:p", "100", outbox.AlreadyApplied)
	expect("submission:p", "99", outbox.Conflict)
	assert("succeeded", 900, 0, 0, 1)
	expect("return:a", "", outbox.Applied)
	expect("return:a", "40", outbox.AlreadyApplied)
	assert("succeeded", 940, 0, 40, 2)
	expect("return:b", "61", outbox.Rejected)
	expect("return:c", "60", outbox.Applied)
	assert("succeeded", 1000, 0, 100, 3)
}
