package pgtx

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/tx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Embedded interfaces supply pgx.Tx's methods; these tests only compare
// handles, so invoking any method would itself be a test failure.
type comparableHandle struct {
	pgx.Tx
	value any
}

func TestDoRejectsNonComparableHandleBeforeBegin(t *testing.T) {
	for _, handle := range []pgx.Tx{
		comparableHandle{value: []string{"x"}},
		comparableHandle{value: map[string]string{"x": "y"}},
		comparableHandle{value: [1]any{[]string{"x"}}},
		sliceHandle{values: []string{"x"}},
	} {
		// A private marker fixture exercises the actual Do guard. The nil
		// embedded Tx makes any accidental Begin call panic, so this asserts
		// rejection before touching the handle as well as before the callback.
		ctx := context.WithValue(tx.With(context.Background(), handle), scopeKey{},
			transactionMarker{scope: transactionScope{}, handle: handle})
		ran := false
		err := New(nil).Do(ctx, func(context.Context) error { ran = true; return nil })
		if err == nil || !strings.Contains(err.Error(), "事务句柄") || ran {
			t.Fatalf("Do must reject incomparable handle before Begin/callback: err=%v ran=%v", err, ran)
		}
	}
}

type sliceHandle struct {
	pgx.Tx
	values []string
}

func TestSameTxRejectsNonComparableValues(t *testing.T) {
	a, b := &comparableHandle{}, &comparableHandle{}
	for _, tc := range []struct {
		name string
		a, b pgx.Tx
		want bool
	}{
		{"same pointer", a, a, true},
		{"different pointer", a, b, false},
		{"nil mismatch", a, nil, false},
		{"both nil", nil, nil, true},
		{"slice type", sliceHandle{values: []string{"x"}}, sliceHandle{values: []string{"x"}}, false},
		// The struct type is comparable, but its interface field contains a
		// slice. reflect.Type.Comparable alone would still allow a panic.
		{"slice inside interface", comparableHandle{value: []string{"x"}}, comparableHandle{value: []string{"x"}}, false},
		{"different value comparability", comparableHandle{value: "x"}, comparableHandle{value: []string{"x"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sameTx(tc.a, tc.b); got != tc.want {
				t.Fatalf("sameTx = %v, want %v", got, tc.want)
			}
		})
	}
}

type execCall struct {
	sql  string
	args []any
}

type recordingTx struct {
	pgx.Tx
	calls []execCall
	err   error
}

func (r *recordingTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	r.calls = append(r.calls, execCall{sql: sql, args: args})
	return pgconn.CommandTag{}, r.err
}

func TestApplyScopeSingleRoundTrip(t *testing.T) {
	tests := []struct {
		name      string
		scope     transactionScope
		wantCalls int
		wantSQL   string
		wantArgs  []any
	}{
		{
			name:      "none",
			scope:     transactionScope{},
			wantCalls: 0,
		},
		{
			name:      "tenant mode without tenantID or readAll",
			scope:     transactionScope{tenant: true},
			wantCalls: 0,
		},
		{
			name:      "non-tenant ignores readAll",
			scope:     transactionScope{tenant: false, readAll: true},
			wantCalls: 0,
		},
		{
			name:      "routed only",
			scope:     transactionScope{routed: true, schema: "p_br"},
			wantCalls: 1,
			wantSQL:   "SELECT set_config('search_path', $1, true)",
			wantArgs:  []any{"p_br"},
		},
		{
			name:      "routed non-tenant ignores readAll",
			scope:     transactionScope{routed: true, schema: "p_br", tenant: false, readAll: true},
			wantCalls: 1,
			wantSQL:   "SELECT set_config('search_path', $1, true)",
			wantArgs:  []any{"p_br"},
		},
		{
			name:      "tenant only",
			scope:     transactionScope{tenant: true, tenantID: "t1"},
			wantCalls: 1,
			wantSQL:   "SELECT set_config('app.tenant_id', $1, true)",
			wantArgs:  []any{"t1"},
		},
		{
			name:      "readAll only",
			scope:     transactionScope{tenant: true, readAll: true},
			wantCalls: 1,
			wantSQL:   "SELECT set_config('app.tenant_scope', 'all', true)",
		},
		{
			name:      "routed + tenant",
			scope:     transactionScope{routed: true, schema: "p_br", tenant: true, tenantID: "t1"},
			wantCalls: 1,
			wantSQL:   "SELECT set_config('search_path', $1, true), set_config('app.tenant_id', $2, true)",
			wantArgs:  []any{"p_br", "t1"},
		},
		{
			name:      "routed + readAll",
			scope:     transactionScope{routed: true, schema: "p_br", tenant: true, readAll: true},
			wantCalls: 1,
			wantSQL:   "SELECT set_config('search_path', $1, true), set_config('app.tenant_scope', 'all', true)",
			wantArgs:  []any{"p_br"},
		},
		{
			name:      "tenant + readAll",
			scope:     transactionScope{tenant: true, tenantID: "t1", readAll: true},
			wantCalls: 1,
			wantSQL:   "SELECT set_config('app.tenant_id', $1, true), set_config('app.tenant_scope', 'all', true)",
			wantArgs:  []any{"t1"},
		},
		{
			name:      "routed + tenant + readAll",
			scope:     transactionScope{routed: true, schema: "p_br", tenant: true, tenantID: "t1", readAll: true},
			wantCalls: 1,
			wantSQL:   "SELECT set_config('search_path', $1, true), set_config('app.tenant_id', $2, true), set_config('app.tenant_scope', 'all', true)",
			wantArgs:  []any{"p_br", "t1"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recordingTx{}
			if err := applyScope(context.Background(), rec, tc.scope); err != nil {
				t.Fatalf("applyScope unexpected err: %v", err)
			}
			if len(rec.calls) != tc.wantCalls {
				t.Fatalf("Exec calls = %d, want %d (calls=%+v)", len(rec.calls), tc.wantCalls, rec.calls)
			}
			if tc.wantCalls == 1 {
				got := rec.calls[0]
				if got.sql != tc.wantSQL {
					t.Fatalf("SQL = %q, want %q", got.sql, tc.wantSQL)
				}
				if !reflect.DeepEqual(got.args, tc.wantArgs) {
					t.Fatalf("args = %#v, want %#v", got.args, tc.wantArgs)
				}
			}
		})
	}

	t.Run("propagates exec error", func(t *testing.T) {
		boom := errors.New("db err")
		rec := &recordingTx{err: boom}
		err := applyScope(context.Background(), rec, transactionScope{routed: true, schema: "p_br", tenant: true, tenantID: "t1"})
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want wrapping %v", err, boom)
		}
		if len(rec.calls) != 1 {
			t.Fatalf("Exec calls = %d, want 1", len(rec.calls))
		}
	})
}
