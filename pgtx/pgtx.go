// Package pgtx 是 tx.Transactor 的 pgx 实现：事务句柄经 tx.With 藏进 ctx，
// 业务代码只见 context.Context。本包由框架装配注入（组合根 / 模块 Setup），
// 业务包只 import 接口面 appkit/tx；数据层（internal/postgres）经 Bound 获取事务内执行器。
// 无事务时拒绝执行。独立读取使用 Transactor.View。
package pgtx

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/cleanup"
	"github.com/forgeplex/appkit/internal/metrics"
	"github.com/forgeplex/appkit/tx"
)

// PoolOption 配置连接池。
type PoolOption func(*pgxpool.Config)

// WithAfterConnect 注册连接建立后的回调（典型用途：连接级初始化，如经
// otelpgx 装追踪、SET 本连接生效的 GUC）。
// 多次调用按注册顺序依次执行，任一回调出错该连接即建立失败。
func WithAfterConnect(fn func(context.Context, *pgx.Conn) error) PoolOption {
	return func(c *pgxpool.Config) {
		prev := c.AfterConnect
		if prev == nil {
			c.AfterConnect = fn
			return
		}
		c.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
			if err := prev(ctx, conn); err != nil {
				return err
			}
			return fn(ctx, conn)
		}
	}
}

// WithMaxConns 设置连接池上限。按 DESIGN §8，连接池按数据库共享而非按模块独占。
func WithMaxConns(n int32) PoolOption {
	return func(c *pgxpool.Config) { c.MaxConns = n }
}

// WithQueryExecMode 设置连接的默认 SQL 执行模式（如 PgBouncer transaction pooling
// 下通常需要 pgx.QueryExecModeSimpleProtocol 或 pgx.QueryExecModeExec）。
func WithQueryExecMode(mode pgx.QueryExecMode) PoolOption {
	return func(c *pgxpool.Config) {
		if mode != 0 {
			c.ConnConfig.DefaultQueryExecMode = mode
		}
	}
}

// ParseQueryExecMode 把配置字符串解析为 pgx.QueryExecMode。
// 空字符串返回 (0, nil) 表示沿用 pgx 默认；其余支持 simple_protocol、exec、
// describe_exec、cache_statement、cache_describe（不区分大小写）。
func ParseQueryExecMode(raw string) (pgx.QueryExecMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return 0, nil
	case "simple_protocol":
		return pgx.QueryExecModeSimpleProtocol, nil
	case "exec":
		return pgx.QueryExecModeExec, nil
	case "describe_exec":
		return pgx.QueryExecModeDescribeExec, nil
	case "cache_statement":
		return pgx.QueryExecModeCacheStatement, nil
	case "cache_describe":
		return pgx.QueryExecModeCacheDescribe, nil
	default:
		return 0, fmt.Errorf("pgtx: 未知 query_exec_mode %q（允许 simple_protocol|exec|describe_exec|cache_statement|cache_describe）", raw)
	}
}

// NewPool 解析 DSN、应用选项并建池，随即 Ping 一次——配置错误与数据库不可达
// 都在启动期暴露（fail-fast），而不是留到第一条查询。
func NewPool(ctx context.Context, dsn string, opts ...PoolOption) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("pgtx: 解析 DSN: %w", err)
	}
	// 默认埋点在 opts 之前装：需要自己的 tracer（如 otelpgx）的用户用
	// PoolOption 覆盖掉即可。
	cfg.ConnConfig.Tracer = queryTracer{}
	for _, o := range opts {
		o(cfg)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("pgtx: 创建连接池: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("pgtx: ping: %w", err)
	}
	return pool, nil
}

// queryTracer 给每条 Query/QueryRow/Exec 记一条耗时与结果指标。
// 数据库是最常见的故障源，也是最容易"没埋点所以查不出来"的一层。
type queryTracer struct{}

type traceKey struct{}

// traceState 在 start 时算好 SQL 动词——TraceQueryEnd 拿不到 SQL，
// 而 CommandTag 在出错时是空的，恰好是最需要知道动词的时候。
type traceState struct {
	start time.Time
	op    string
}

func (queryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, traceKey{}, traceState{start: time.Now(), op: metrics.Operation(data.SQL)})
}

func (queryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	st, ok := ctx.Value(traceKey{}).(traceState)
	if !ok {
		return
	}
	metrics.DBQueryOp(ctx, st.op, data.Err, st.start)
}

// Transactor 实现 tx.Transactor。
type Transactor struct {
	pool *pgxpool.Pool
	// tenant 标记 NewTenant 构造：Do 开事务后把 callctx 里的租户身份落成
	// 事务级 GUC，供 RLS 策略读取（见 NewTenant 与 tenant.go）。
	tenant bool
}

var _ tx.Transactor = (*Transactor)(nil)

// New 构造 Transactor。
func New(pool *pgxpool.Pool) *Transactor {
	return &Transactor{pool: pool}
}

// NewTenant 构造租户隔离 Transactor（单 schema 域、按行隔离的形态）：
// 每次 Do 在开启事务后把 callctx 里的租户身份（authn 验签时从令牌 tid
// 焊入）落成事务级 GUC app.tenant_id——RLS 策略（TenantPolicySQL 生成）
// 据此过滤行，业务查询漏写 WHERE tenant_id 也查不到、写不进别家的行。
//
// 租户身份为空时不设 GUC：租户业务表的策略函数会对缺 GUC 的查询响亮
// 报错（见 TenantScopeSQL），而基础设施表（outbox/idem/audit——无
// tenant_id 列、无策略）的操作不受影响。跨租户批处理逐租户 callctx.With
// 后各开一次 Do；迁移文件内的跨租户回填在同一文件里先回填后挂策略。
//
// ctx 带 tx.WithReadAllTenants 标记时另落 GUC app.tenant_scope=all：
// SELECT 放开全部租户的行（tenant_isolation_read_all 策略），写入仍只能
// 落当前租户。标记须在最外层 Do 之前打——嵌套 Do 内切换模式报错，
// 因为 SET LOCAL 的作用域是整个事务而不是 savepoint。
func NewTenant(pool *pgxpool.Pool) *Transactor {
	return &Transactor{pool: pool, tenant: true}
}

// transactionScope is the complete transaction-local state pgtx can change.
// PostgreSQL SET LOCAL persists after a nested savepoint is released, therefore
// every nested Do must derive exactly the same state as its outer transaction.
// Empty tenant is significant: it differs from a tenant-scoped transaction.
type transactionScope struct {
	tenant   bool
	tenantID string
	readAll  bool
}

type transactionMarker struct {
	frame  *transactionFrame
	scope  transactionScope
	handle pgx.Tx
}

// scopeKey carries the scope and exact pgx transaction established by pgtx.Do.
// It is private deliberately: callers may derive contexts, but cannot
// manufacture a trusted marker for an existing pgx transaction.
type scopeKey struct{}

// sameTx checks actual values with reflect.Value.Comparable, not merely
// reflect.Type.Comparable: a comparable struct type may hold a slice inside an
// interface field. Value.Comparable checks those contents too and guarantees
// that a subsequent interface equality will not panic. Uncomparable handles
// are conservatively not trusted as the marker's transaction.
func sameTx(a, b pgx.Tx) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	aValue, bValue := reflect.ValueOf(a), reflect.ValueOf(b)
	if aValue.Type() != bValue.Type() || !aValue.Comparable() || !bValue.Comparable() {
		return false
	}
	return aValue.Interface() == bValue.Interface()
}

func (t *Transactor) deriveScope(ctx context.Context) (transactionScope, error) {
	s := transactionScope{tenant: t.tenant, readAll: tx.ReadsAllTenants(ctx)}
	if t.tenant {
		s.tenantID = callctx.From(ctx).TenantID
	}
	return s, nil
}

// applyScope installs the already checked, transaction-local state in at most
// one round-trip. Values are passed as query parameters.
func applyScope(ctx context.Context, ptx pgx.Tx, s transactionScope) error {
	var exprs []string
	var args []any
	if s.tenant {
		if s.tenantID != "" {
			args = append(args, s.tenantID)
			exprs = append(exprs, fmt.Sprintf("set_config('%s', $%d, true)", tenantGUC, len(args)))
		}
		if s.readAll {
			exprs = append(exprs, "set_config('"+tenantScopeGUC+"', 'all', true)")
		}
	}
	if len(exprs) == 0 {
		return nil
	}
	if _, err := ptx.Exec(ctx, "SELECT "+strings.Join(exprs, ", "), args...); err != nil {
		return fmt.Errorf("pgtx: 设置事务作用域: %w", err)
	}
	return nil
}

// schemaRe 与 pgmigrate/outbox 的约束一致：标识符（schema 名、表名）会
// 拼进 SQL，白名单防注入。
var schemaRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// beginner 抽象 pool 与 pgx.Tx 共同的 Begin：后者的 Begin 即 savepoint，
// 嵌套 Do 因此天然获得部分回滚语义。
type beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Do 划定一个事务边界：ctx 无事务则在池上开新事务；已有事务（嵌套 Do）则在
// 其上开 savepoint。fn 返回错误或 panic 都会回滚（panic 回滚后继续抛出），
// 否则提交。fn 收到的 ctx 携带事务句柄，经 Bound 取到的执行器只能在该作用域内使用。
//
// 嵌套只接受 pgtx.Do 建立的原事务 ctx，且租户模式、tenant ID 与读全部模式
// 必须相同。手工注入 raw pgx.Tx 或替换 ctx 的事务句柄
// 无法验证作用域，直接拒绝；应由最外层 pgtx.Do 建立事务并传递 callback ctx。
// 不同 Transactor 可在同一有效作用域内嵌套，仍使用 savepoint。
//
// 收尾靠无条件 defer 而非 recover：recover 兜不住 runtime.Goexit（testing
// 的 t.Fatal/FailNow 即是），Goexit 下事务既不提交也不回滚 = 连接泄漏到
// 进程退出。defer 在返回、panic、Goexit 三种退出路径下都执行，连接必归还。
func (t *Transactor) Do(ctx context.Context, fn func(ctx context.Context) error) error {
	if t == nil || ctx == nil || fn == nil {
		return ErrWriterScope
	}
	return t.do(ctx, fn, false)
}

// View runs one storage query group in an independent, read-only PostgreSQL
// transaction. It never turns a read adapter into a writer inside Atomic.
func (t *Transactor) View(ctx context.Context, fn func(context.Context, DB) error) error {
	if t == nil || t.pool == nil || ctx == nil || fn == nil || tx.HasTx(ctx) || ctx.Value(scopeKey{}) != nil {
		return ErrWriterScope
	}
	return t.do(ctx, func(tc context.Context) error { return fn(tc, tc.Value(scopeKey{}).(transactionMarker).handle) }, true)
}

func (t *Transactor) do(ctx context.Context, fn func(ctx context.Context) error, readOnly bool) (err error) {
	var b beginner = t.pool
	nested := false
	var nestedHandle pgx.Tx
	var parent *transactionFrame
	if h := tx.Value(ctx); h != nil {
		cur, ok := h.(pgx.Tx)
		if !ok {
			return fmt.Errorf("pgtx: ctx 携带的事务句柄是 %T 而非 pgx.Tx：混用了不同的 Transactor 实现", h)
		}
		b = cur
		nested = true
		nestedHandle = cur
	}

	scope, err := t.deriveScope(ctx)
	if err != nil {
		return err
	}
	if nested {
		outer, ok := ctx.Value(scopeKey{}).(transactionMarker)
		if !ok {
			return errors.New("pgtx: ctx 带有未由 pgtx.Do 建立的事务，无法验证嵌套事务作用域")
		}
		if !sameTx(outer.handle, nestedHandle) {
			return errors.New("pgtx: ctx 的事务句柄与已建立的嵌套事务作用域不匹配")
		}
		parent = outer.frame
		if parent == nil || !parent.live.Load() || parent.busy.Load() {
			return errors.New("pgtx: 嵌套事务已失效")
		}
		if parent.pool != t.pool || ctx.Value(writerKey{}) == nil {
			return ErrWriterScope
		}
		if outer.scope != scope {
			return errors.New("pgtx: 嵌套事务内切换作用域——tenant 与读全部模式必须在最外层 Do 之前确定" +
				"（SET LOCAL 延续到外层事务结束，savepoint 内切换会改变外层事务）")
		}
	}
	if t.pool == nil || (!nested && (ctx.Value(writerKey{}) != nil || ctx.Value(scopeKey{}) != nil)) {
		return ErrWriterScope
	}
	frame := &transactionFrame{parent: parent, pool: t.pool}
	if parent != nil {
		frame.pool = parent.pool
		parent.busy.Store(true)
		defer parent.busy.Store(false)
	}
	var ptx pgx.Tx
	if readOnly {
		ptx, err = t.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	} else {
		ptx, err = b.Begin(ctx)
	}
	if err != nil {
		return fmt.Errorf("pgtx: 开启事务: %w", err)
	}

	committed := false
	defer func() {
		if !committed {
			// 已提交/已收尾的事务再 Rollback 得 ErrTxClosed，忽略；其余回滚
			// 失败并进返回错误（panic/Goexit 路径 err 无人消费，并进去无害）。
			rbCtx, cancel := rollbackCtx(ctx)
			defer cancel()
			if rbErr := ptx.Rollback(rbCtx); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
				err = errors.Join(err, fmt.Errorf("pgtx: 回滚: %w", rbErr))
			}
		}
	}()

	if err := applyScope(ctx, ptx, scope); err != nil {
		return err
	}
	frame.live.Store(true)
	defer frame.live.Store(false)
	fnCtx := context.WithValue(tx.With(ctx, ptx), scopeKey{}, transactionMarker{scope: scope, handle: ptx, frame: frame})
	if !readOnly && parent == nil {
		err = withWriter(fnCtx, t.pool, fn)
	} else {
		err = fn(fnCtx)
	}
	if err != nil {
		return err
	}
	if err := ptx.Commit(ctx); err != nil {
		return fmt.Errorf("pgtx: 提交: %w", err)
	}
	committed = true
	return nil
}

// rollbackCtx 剥离取消信号并设置独立上限：fn 常因 ctx 取消而失败，若回滚也用
// 已取消的 ctx，ROLLBACK 发不出去，连接会被整个废弃；但无限期 WithoutCancel
// 又可能把收尾永久挂住。回滚必须在有限预算内尽力完成以归还健康连接。
func rollbackCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return cleanup.Context(ctx)
}

// DB 与 sqlc 生成代码的 DBTX 接口签名一致：pgx.Tx 与 *pgxpool.Pool 都满足它，
// 受管代码只从 View 或事务内的 Writer 取得它。含 SendBatch——sqlc 只要在
// 任意一条查询上见到批处理注解（:batchexec/:batchmany/:copyfrom 等），就会
// 给该包共享的 DBTX 整体加上 SendBatch，缺它则 Writer 的返回值赋给生成的
// Querier 时编译不过。
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

var (
	_ DB = (*pgxpool.Pool)(nil)
	_ DB = (pgx.Tx)(nil)
)

// Bound returns the sqlc writer of a live Do or Atomic callback. A missing,
// unrelated or expired scope never falls back to the pool. A nil *Writer
// rejects every DB operation with ErrWriterScope, including deferred Scan.
func Bound(ctx context.Context, pool *pgxpool.Pool) *Writer {
	if ctx == nil {
		return nil
	}
	w, _ := ctx.Value(writerKey{}).(*Writer)
	if w == nil {
		return nil
	}
	if pool == nil || w.frame == nil || w.frame.pool != pool || !w.frame.live.Load() || !tx.HasTx(ctx) {
		w.reject()
		return nil
	}
	return w
}
