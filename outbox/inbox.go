package outbox

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/pgtx"
)

// InboxWithTransactor 把 next 包装为幂等消费者，并使用 transactor 划定事务边界。
// pool 必须与 transactor 使用同一个连接池。pgtx.Bound 返回当前事务的
// *pgtx.Writer，上下文或连接池不匹配时在执行首条 SQL 前失败。
//
// 事务由 pgtx.Do 建立而不是手工把 raw pgx.Tx 塞入 ctx：因此仍然保留 pgtx
// v0.9.3 的私有 marker、事务句柄身份和 tenant/read-all 作用域校验。
// next 收到的 ctx 携带该事务，业务层再次调用任意同作用域 Transactor.Do 会
// 开 savepoint；next 失败或 panic 时 Inbox 占位与业务写一并回滚。
func InboxWithTransactor(pool *pgxpool.Pool, transactor *pgtx.Transactor, schema, consumer string, next appkit.EventHandler) appkit.EventHandler {
	if consumer == "" {
		panic("outbox: Inbox 的 consumer 不能为空（去重按 (consumer, event_id)）")
	}
	if transactor == nil {
		panic("outbox: InboxWithTransactor 的 transactor 不能为空")
	}
	mustSchema(schema)
	insertSQL := fmt.Sprintf(
		`INSERT INTO %s.inbox (consumer, event_id, topic) VALUES ($1, $2, $3) ON CONFLICT (consumer, event_id) DO NOTHING`,
		ident(schema))

	return func(ctx context.Context, evt appkit.Event) error {
		if evt.ID == "" {
			// 无 ID 无从去重；重试也不会好，直接判为坏事件（Permanent 标记，
			// 消息总线适配器据此立即终止重试并转入死信队列）。
			return Permanent(apperr.InvalidArgument("outbox: 事件缺少 ID，无法去重（topic %q）", evt.Topic))
		}
		if err := transactor.Do(ctx, func(txctx context.Context) error {
			tag, err := pgtx.Bound(txctx, pool).Exec(txctx, insertSQL, consumer, evt.ID, evt.Topic)
			if err != nil {
				return fmt.Errorf("outbox: 写入 inbox（事件 %s）: %w", evt.ID, err)
			}
			if tag.RowsAffected() == 0 {
				return nil
			}
			return next(txctx, evt)
		}); err != nil {
			return fmt.Errorf("outbox: 处理 inbox 事件 %s: %w", evt.ID, err)
		}
		return nil
	}
}
