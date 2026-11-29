// Package outbox 实现事务性事件外发（transactional outbox）与幂等消费（inbox）。
//
// 写路径：业务在 tx.Do 事务内经 Publisher.Publish（或低层 Publish）落表，
// 业务写与事件落表同事务提交——「忘发事件」与「业务回滚了事件却发出去」
// 都不可能发生（DESIGN §7）。业务包只需依赖自定义的单方法发布接口，
// 装配时注入 *Publisher 即可，无须 import 任何 infra 包。
//
// 读路径（Relay）按 claim/lease 两段式投递：
//   - claim：短事务内以 FOR UPDATE SKIP LOCKED 选中到期未发布事件并写
//     claimed_until 租约与 claim_token fencing 令牌，立即提交——投递期间不占用连接池连接；
//   - 投递：逐条调 Bus.Publish（进程内 DirectBus，或未来的 NATS/Kafka 适配），
//     handler panic 会被恢复并按失败处理；
//   - 收尾：成功/失败/释放都必须匹配 claim_token；成功者标记 published_at；失败者记 attempts 与指数退避
//     next_attempt_at（封顶 5 分钟），超过重试上限置 failed_at 进入死信，
//     移出投递热路径等待人工介入。
//
// 投递语义：至少一次；批内按 created_at 尽力保序——单条失败即停止本批后续
// 投递，但失败者随退避让位，不会永久阻塞后续事件。进程在投递与收尾之间
// 崩溃时，租约到期后由任一副本接管重投。消费方用 Inbox 按 (consumer,
// event_id) 去重，整体达成「至少一次投递、至多一次生效」。
package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/tx"
)

// schemaRe 是全框架统一的 schema 名约束。schema 会被拼进 SQL 语句，
// 此校验同时杜绝注入。
var schemaRe = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// mustSchema 校验失败即 panic：schema 名在构造期写死，属编程错误；
// Register/Setup 阶段的 panic 由 appkit 捕获为启动错误（fail-fast）。
func mustSchema(schema string) {
	if !schemaRe.MatchString(schema) {
		panic(fmt.Sprintf("outbox: schema 名 %q 不合法（须匹配 %s）", schema, schemaRe))
	}
}

// ident 给已通过校验的 schema 加双引号，避免与 SQL 保留字冲突。
func ident(schema string) string { return `"` + schema + `"` }

const migrationTemplate = `CREATE TABLE IF NOT EXISTS %[1]soutbox (
    id              uuid        PRIMARY KEY,
    topic           text        NOT NULL,
    payload         jsonb       NOT NULL,
    meta            jsonb,
    attempts        int         NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    claimed_until   timestamptz,
    claim_token     uuid,
    failed_at       timestamptz,
    last_error      text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    published_at    timestamptz
);

CREATE INDEX IF NOT EXISTS outbox_unpublished_idx
    ON %[1]soutbox (created_at) WHERE published_at IS NULL AND failed_at IS NULL;

CREATE TABLE IF NOT EXISTS %[1]sinbox (
    consumer     text        NOT NULL,
    event_id     uuid        NOT NULL,
    topic        text        NOT NULL,
    processed_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (consumer, event_id)
);

COMMENT ON TABLE %[1]soutbox IS '事务性事件外发：业务写与事件落表同事务提交，relay 轮询后投递。';
COMMENT ON COLUMN %[1]soutbox.meta IS 'callctx 白名单快照——事件是异步的，投递时原请求的 ctx 早已消失。';
COMMENT ON COLUMN %[1]soutbox.claimed_until IS 'relay 的领取租约到期时刻，过期后其它副本可重新领取。';
COMMENT ON COLUMN %[1]soutbox.claim_token IS 'relay claim 的 fencing 令牌；收尾更新必须匹配当前 owner。';
COMMENT ON TABLE %[1]sinbox IS '事件消费去重：主键 (consumer, event_id)，同一事件每个消费者各消费一次。';
`

// MigrationSQL 返回 outbox/inbox 两张表的 DDL，域 repo 把它写进自己 schema
// 的迁移（DESIGN §8：outbox/inbox 每 schema 一套）。语句幂等，可重复执行。
// 待投递行走部分索引（排除已发布与死信），扫描代价只随积压量增长而不随
// 历史总量增长。inbox 主键为 (consumer, event_id)：同一事件可被多个消费者
// 各自消费一次。schema 不合法时 panic。
func MigrationSQL(schema string) string {
	mustSchema(schema)
	return fmt.Sprintf(migrationTemplate, ident(schema)+".")
}

// MigrationSQLUpgrade 返回已应用旧版基础迁移升级 outbox fencing 所需的 DDL。
// 历史迁移不可改；已有域必须把本函数输出写入新的版本迁移，再与代码一起发布。
// 语句可重复执行，schema 不合法时 panic。
func MigrationSQLUpgrade(schema string) string {
	mustSchema(schema)
	return fmt.Sprintf(
		`ALTER TABLE %soutbox ADD COLUMN IF NOT EXISTS claim_token uuid;
COMMENT ON COLUMN %soutbox.claim_token IS 'relay claim 的 fencing 令牌；收尾更新必须匹配当前 owner。';
`, ident(schema)+".", ident(schema)+".")
}

// MigrationSQLBare 返回无 schema 前缀的 outbox/inbox DDL，供分区域域
// （appkit new domain -partitioned）的迁移使用：目标 schema 由 pgmigrate
// 在应用时经 SET LOCAL search_path 落位（见 pgmigrate包文档）。带前缀版
// 是单 schema 域的事实源；两版的列定义必须保持一致。
func MigrationSQLBare() string {
	return fmt.Sprintf(migrationTemplate, "")
}

// MigrationSQLBareUpgrade 是 MigrationSQLUpgrade 的分区域版本：目标表由
// pgmigrate 当前 search_path 决定。已有分区域域也必须新增迁移文件，而不能改已应用的
// 基础迁移。
func MigrationSQLBareUpgrade() string {
	return `ALTER TABLE outbox ADD COLUMN IF NOT EXISTS claim_token uuid;
COMMENT ON COLUMN outbox.claim_token IS 'relay claim 的 fencing 令牌；收尾更新必须匹配当前 owner。';
`
}

// errNoTx：Publish 的运行时守卫。与 contract 的「事务内禁跨模块调用」互为镜像：
// 事件落表必须在业务事务内，同码便于两类边界违规统一告警。
var errNoTx = apperr.New(apperr.CodeTxBoundary, http.StatusInternalServerError,
	"outbox.Publish 必须在事务内调用（tx.Do）：业务写与事件落表必须同事务提交")

// Publish 是发布的低层入口，供 Publisher 与自带 pgtx.DB 的装配代码复用；
// 业务包应经 Publisher（依赖自定义单方法接口）发事件，避免 import infra。
// 在当前事务内把事件写入 {schema}.outbox。db 传 pgtx.From(ctx, pool)
// 的结果（Do 之内它就是当前事务）。evt.ID 为空时生成新 uuid，非空时必须是 uuid。
// Payload 须为 JSON（jsonb 列），为空时落 JSON null。
func Publish(ctx context.Context, db pgtx.DB, schema string, evt appkit.Event) error {
	if !tx.HasTx(ctx) {
		return errNoTx.WithDetail("topic", evt.Topic)
	}
	if !schemaRe.MatchString(schema) {
		return apperr.InvalidArgument("outbox: schema 名 %q 不合法", schema)
	}
	if evt.Topic == "" {
		return apperr.InvalidArgument("outbox: 事件缺少 topic")
	}
	id := evt.ID
	if id == "" {
		id = uuid.NewString()
	} else if _, err := uuid.Parse(id); err != nil {
		return apperr.InvalidArgument("outbox: 事件 ID %q 不是合法 uuid", id).WithCause(err)
	}

	payload := evt.Payload
	if len(payload) == 0 {
		payload = []byte("null")
	}
	// 把 callctx 白名单快照进事件 meta：事件是异步的，投递时原请求的 ctx
	// 早没了，不在这里存下来，链路就断在 outbox 表这一行上。
	// 写副本而不是改 evt.Meta——调用方传进来的 map 不该被我们改。
	metaMap := callctx.ToMap(callctx.From(ctx), maps.Clone(evt.Meta))
	var meta []byte
	if len(metaMap) > 0 {
		m, err := json.Marshal(metaMap)
		if err != nil {
			return fmt.Errorf("outbox: 序列化事件 meta: %w", err)
		}
		meta = m
	}

	insertSQL := fmt.Sprintf(
		`INSERT INTO %s.outbox (id, topic, payload, meta) VALUES ($1, $2, $3, $4)`,
		ident(schema))
	if _, err := db.Exec(ctx, insertSQL, id, evt.Topic, payload, meta); err != nil {
		return fmt.Errorf("outbox: 写入 outbox（topic %q）: %w", evt.Topic, err)
	}
	return nil
}

// Publisher 是面向业务层的事件发布器。业务包自定义单方法接口（方法签名
// Publish(ctx context.Context, evt appkit.Event) error）并声明依赖，装配时
// 注入 *Publisher——业务代码由此做到零 infra import（不见 pgtx/pgx）。
type Publisher struct {
	pool   *pgxpool.Pool
	schema string
}

// NewPublisher 构造 Publisher。schema 不合法时 panic。
func NewPublisher(pool *pgxpool.Pool, schema string) *Publisher {
	mustSchema(schema)
	return &Publisher{pool: pool, schema: schema}
}

// Publish 在当前事务内把事件写入 {schema}.outbox。必须在 tx.Do 之内调用，
// 否则返回 TX_BOUNDARY 错误——语义与包级 Publish 完全一致。
func (p *Publisher) Publish(ctx context.Context, evt appkit.Event) error {
	return Publish(ctx, pgtx.From(ctx, p.pool), p.schema, evt)
}

type schemaRouter struct {
	fn func(context.Context) (string, error)
}

// RoutedPublisher 是面向分区域（P+T）业务层的事件发布器：每次 Publish 通过
// route 从 ctx 解析目标分区 schema，再在同一事务内写入该分区的 outbox 表。
// 与 pgtx.NewRoutedTenant 对齐——业务包依然只依赖单方法接口，不感知分区路由。
type RoutedPublisher struct {
	pool  *pgxpool.Pool
	route *schemaRouter
}

// NewRoutedPublisher 构造分区域事件发布器。route 为 nil 时 panic。
func NewRoutedPublisher(pool *pgxpool.Pool, route func(context.Context) (string, error)) *RoutedPublisher {
	if route == nil {
		panic("outbox: NewRoutedPublisher 的 route 为 nil——固定 schema 请用 NewPublisher")
	}
	return &RoutedPublisher{pool: pool, route: &schemaRouter{fn: route}}
}

// Publish 解析目标分区 schema 并在当前事务内写入 {schema}.outbox。
func (p *RoutedPublisher) Publish(ctx context.Context, evt appkit.Event) error {
	if p == nil || p.route == nil || p.route.fn == nil {
		return apperr.InvalidArgument("outbox: RoutedPublisher 未初始化")
	}
	schema, err := p.route.fn(ctx)
	if err != nil {
		return err
	}
	if schema == "" {
		return apperr.InvalidArgument("outbox: 分区路由返回空 schema")
	}
	return Publish(ctx, pgtx.From(ctx, p.pool), schema, evt)
}
