package pgtx_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/tx"
)

func TestMissingSinkExecutor(t *testing.T) {
	// A typed nil still satisfies pgx.Tx and survives an interface assertion.
	ctx := tx.With(t.Context(), (*pgxpool.Tx)(nil))
	event := appkit.Event{Topic: "fixture.updated"}
	entry := audit.Entry{Actor: "user", Action: "update", Entity: "item"}
	for _, db := range []pgtx.DB{nil, (*pgxpool.Pool)(nil), (*pgxpool.Tx)(nil), (*pgtx.Writer)(nil)} {
		if err := pgtx.CheckWriter(ctx, db); !errors.Is(err, pgtx.ErrWriterScope) {
			t.Errorf("CheckWriter(%T) = %v", db, err)
		}
		if err := outbox.Publish(ctx, db, "items", event); !errors.Is(err, pgtx.ErrWriterScope) {
			t.Errorf("Publish(%T) = %v", db, err)
		}
	}
	for name, err := range map[string]error{
		"publisher": outbox.NewPublisher(nil, "items").Publish(ctx, event),
		"recorder":  audit.NewRecorder(nil, "items").Record(ctx, entry),
		"audit":     audit.Record(ctx, nil, "items", entry),
	} {
		if !errors.Is(err, pgtx.ErrWriterScope) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestInvalidSinkCannotCommitAtomic(t *testing.T) {
	pool := dbtest.Pool(t)
	runner := pgtx.New(pool)
	schema := dbtest.Schema(t, pool, "sink", func(name string) string {
		return "CREATE TABLE " + name + ".effects (id int);"
	})
	entry := audit.Entry{Actor: "user", Action: "update", Entity: "item"}
	event := appkit.Event{Topic: "fixture.updated"}
	ctx := t.Context()
	for _, tc := range []struct {
		name string
		call func(context.Context, *pgtx.Writer) error
	}{
		{"nil DB", func(tc context.Context, _ *pgtx.Writer) error { return outbox.Publish(tc, nil, "items", event) }},
		{"nil publisher pool", func(tc context.Context, _ *pgtx.Writer) error {
			return outbox.NewPublisher(nil, "items").Publish(tc, event)
		}},
		{"nil recorder pool", func(tc context.Context, _ *pgtx.Writer) error {
			return audit.NewRecorder(nil, "items").Record(tc, entry)
		}},
		{"outer audit context", func(_ context.Context, w *pgtx.Writer) error { return audit.Record(ctx, w, "items", entry) }},
		{"stripped recorder", func(tc context.Context, _ *pgtx.Writer) error {
			return audit.NewRecorder(pool, "items").Record(tx.Strip(tc), entry)
		}},
		{"stripped context", func(tc context.Context, w *pgtx.Writer) error { return outbox.Publish(tx.Strip(tc), w, "items", event) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := runner.Atomic(ctx, func(tcCtx context.Context, w *pgtx.Writer) error {
				if _, err := w.Exec(tcCtx, "INSERT INTO "+schema+".effects VALUES (1)"); err != nil {
					return err
				}
				if err := tc.call(tcCtx, w); err == nil {
					t.Fatal("invalid sink succeeded")
				}
				return nil
			})
			if !errors.Is(err, pgtx.ErrWriterScope) {
				t.Fatalf("callback ignored sink error, got %v", err)
			}
			var count int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+schema+".effects").Scan(&count); err != nil || count != 0 {
				t.Fatalf("prior write survived: count=%d err=%v", count, err)
			}
		})
	}
}
