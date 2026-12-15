package outbox_test

import (
	"context"
	"errors"
	"testing"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
)

func TestDurableFacts(t *testing.T) {
	pool := dbtest.Pool(t)
	schema := dbtest.Schema(t, pool, "facts", func(s string) string { return pgtx.TenantScopeSQL(s) + outbox.FactMigrationSQL(s, true) })
	ctx := callctx.With(t.Context(), callctx.Meta{TenantID: "tenant-a"})
	if _, err := pool.Exec(ctx, "CREATE TABLE "+schema+".effects(id text)"); err != nil {
		t.Fatal(err)
	}
	f := outbox.Fact{Consumer: "inventory", Key: "reservation-1", Evidence: []byte("verified")}
	run := func(input outbox.Fact, handle outbox.FactHandler) (outbox.FactStatus, error) {
		var result outbox.FactStatus
		err := pgtx.NewTenant(pool).Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
			var e error
			if input.Evidence == nil {
				result, e = outbox.RecoverFact(tc, w, schema, input.Consumer, input.Key, handle)
			} else {
				result, e = outbox.ReceiveFact(tc, w, schema, input, handle)
			}
			return e
		})
		return result, err
	}
	waiting := func(outbox.Fact) (outbox.FactDecision, error) {
		return outbox.FactDecision{Status: outbox.Waiting}, nil
	}
	if s, err := run(f, waiting); s != outbox.Waiting || err != nil {
		t.Fatal(s, err)
	}
	mismatch := f
	mismatch.Evidence = []byte("different")
	if s, err := run(mismatch, waiting); s != outbox.Conflict || err != nil {
		t.Fatal(s, err)
	}
	recoverable := f
	recoverable.Evidence = nil
	apply := func(stop error) outbox.FactHandler {
		return func(v outbox.Fact) (outbox.FactDecision, error) {
			if string(v.Evidence) != "verified" {
				return outbox.FactDecision{}, errors.New("wrong persisted evidence")
			}
			return outbox.FactDecision{Status: outbox.Applied, Effect: func(tc context.Context, w *pgtx.Writer) error {
				if _, err := w.Exec(tc, "INSERT INTO "+schema+".effects VALUES ($1)", v.Key); err != nil {
					return err
				}
				return stop
			}}, nil
		}
	}
	crash := errors.New("injected failure")
	if _, err := run(recoverable, apply(crash)); !errors.Is(err, crash) {
		t.Fatal(err)
	}
	type attempt struct {
		s   outbox.FactStatus
		err error
	}
	results := make(chan attempt, 2)
	for _, v := range []outbox.Fact{recoverable, f} {
		go func() { s, e := run(v, apply(nil)); results <- attempt{s, e} }()
	}
	counts := map[outbox.FactStatus]int{}
	for range 2 {
		a := <-results
		if a.err != nil {
			t.Fatal(a.err)
		}
		counts[a.s]++
	}
	if counts[outbox.Applied] != 1 || counts[outbox.AlreadyApplied] != 1 {
		t.Fatal(counts)
	}
	if s, e := run(f, apply(nil)); e != nil || s != outbox.AlreadyApplied {
		t.Fatal(s, e)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+schema+".effects").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
