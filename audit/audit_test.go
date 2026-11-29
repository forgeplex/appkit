package audit_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/tx"
)

// txMarked 只为走过 HasTx 守卫以测试字段校验，不触库。
func txMarked(ctx context.Context) context.Context { return tx.With(ctx, struct{}{}) }

func TestMigrationSQLRejectsBadSchema(t *testing.T) {
	for _, s := range []string{"", "Order", "a.b", `x"; DROP`, "1abc"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("schema %q 应被拒绝", s)
				}
			}()
			audit.MigrationSQL(s)
		}()
	}
}

// 框架自己也守「建表就写说明」这条：机检见 internal/schemadoc 的
// TestFrameworkTablesAllDocumented，这里只留一条不需要 DB 的哨兵。
func TestMigrationSQLDocumentsTable(t *testing.T) {
	sql := audit.MigrationSQL("ledger")
	if want := `COMMENT ON TABLE "ledger".audit_log IS '`; !strings.Contains(sql, want) {
		t.Errorf("缺少 %q:\n%s", want, sql)
	}
}

func TestRecordOutsideTxRejected(t *testing.T) {
	r := audit.NewRecorder(nil, "demo")
	err := r.Record(context.Background(), audit.Entry{Actor: "a", Action: "b", Entity: "c"})
	if !apperr.Is(err, apperr.CodeTxBoundary) {
		t.Fatalf("事务外 Record 应返回 TX_BOUNDARY，实际 %v", err)
	}
}

func TestRecordValidation(t *testing.T) {
	r := audit.NewRecorder(nil, "demo")
	// 用带事务标记的 ctx 走到字段校验（不会触库）。
	ctx := txMarked(context.Background())
	err := r.Record(ctx, audit.Entry{Actor: "a"})
	if !apperr.Is(err, apperr.CodeInvalidArgument) {
		t.Fatalf("缺必填字段应返回 INVALID_ARGUMENT，实际 %v", err)
	}
}

func TestRecordIntegration(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Pool(t)
	schema := dbtest.Schema(t, pool, "audit_t", audit.MigrationSQL)

	rec := audit.NewRecorder(pool, schema)
	transactor := pgtx.New(pool)

	// 提交路径：审计随事务可见。
	err := transactor.Do(ctx, func(ctx context.Context) error {
		return rec.Record(ctx, audit.Entry{
			Actor: "user-1", Action: "entry.post", Entity: "ledger_entry", EntityID: "e-1",
			Before: nil, After: map[string]any{"amount": "10.50"}, Meta: map[string]string{"ip": "127.0.0.1"},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := count(t, pool, schema); got != 1 {
		t.Fatalf("提交后审计条数 = %d, want 1", got)
	}

	// 回滚路径：审计与业务同生共死。
	boom := fmt.Errorf("boom")
	err = transactor.Do(ctx, func(ctx context.Context) error {
		if err := rec.Record(ctx, audit.Entry{Actor: "u", Action: "x", Entity: "y", EntityID: "z"}); err != nil {
			return err
		}
		return boom
	})
	if err == nil {
		t.Fatal("应返回业务错误")
	}
	if got := count(t, pool, schema); got != 1 {
		t.Fatalf("回滚后审计条数 = %d, want 1", got)
	}

	// NULL 语义：Before/Meta 为 nil 时列为 NULL。
	_ = transactor.Do(ctx, func(ctx context.Context) error {
		return rec.Record(ctx, audit.Entry{Actor: "u", Action: "a", Entity: "e", EntityID: "1"})
	})
	var nullBefore int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM "`+schema+`".audit_log WHERE before IS NULL AND entity_id = '1'`).Scan(&nullBefore); err != nil {
		t.Fatal(err)
	}
	if nullBefore != 1 {
		t.Fatalf("nil Before 应落为 NULL，count = %d", nullBefore)
	}
}

func count(t *testing.T, pool *pgxpool.Pool, schema string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM "`+schema+`".audit_log`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRoutedRecorderIntegration(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Pool(t)
	sA := dbtest.Schema(t, pool, "audit_ra", audit.MigrationSQL)
	sB := dbtest.Schema(t, pool, "audit_rb", audit.MigrationSQL)
	type partKey struct{}
	schemas := map[string]string{"a": sA, "b": sB}

	rec := audit.NewRoutedRecorder(pool, func(c context.Context) (string, error) {
		p, _ := c.Value(partKey{}).(string)
		s, ok := schemas[p]
		if !ok {
			return "", apperr.InvalidArgument("unknown partition %q", p)
		}
		return s, nil
	})
	txr := pgtx.New(pool)
	for _, p := range []string{"a", "b"} {
		c := context.WithValue(ctx, partKey{}, p)
		if err := txr.Do(c, func(txctx context.Context) error {
			return rec.Record(txctx, audit.Entry{
				Actor: "actor-1", Action: "create", Entity: "order", EntityID: p,
			})
		}); err != nil {
			t.Fatalf("partition %s record: %v", p, err)
		}
	}
	if got := count(t, pool, sA); got != 1 {
		t.Fatalf("schema A count = %d, want 1", got)
	}
	if got := count(t, pool, sB); got != 1 {
		t.Fatalf("schema B count = %d, want 1", got)
	}
	// Unknown partition fails cleanly.
	if err := txr.Do(ctx, func(txctx context.Context) error {
		return rec.Record(txctx, audit.Entry{Actor: "a", Action: "b", Entity: "c"})
	}); !apperr.Is(err, apperr.CodeInvalidArgument) {
		t.Fatalf("unknown partition err = %v, want InvalidArgument", err)
	}
}
