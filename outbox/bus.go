package outbox

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/forgeplex/appkit"
)

// Bus 是 relay 与消息基础设施之间的接缝：单体单库用 DirectBus 直投进程内
// 消费者，拆分部署换 NATS/Kafka 适配——同一接口，业务代码不变（DESIGN §8）。
type Bus interface {
	Publish(ctx context.Context, evt appkit.Event) error
}

// ErrNoSubscriber 表示 DirectBus 找不到与事件 topic 匹配的订阅者。
// relay 必须把它视为投递失败并保留事件，不能标记 published_at。
var ErrNoSubscriber = errors.New("outbox: topic 无订阅者")

// DirectDeadLetterHandler 在 DirectBus 的某个消费者返回 Permanent 错误时被回调，
// 便于单体或测试环境观测被终止投递的死信事件。
type DirectDeadLetterHandler func(ctx context.Context, consumer string, evt appkit.Event, err error)

type directSub struct {
	consumer string
	handler  appkit.EventHandler
}

// DirectBus 是进程内直投 Bus：Publish 同步调用 topic 下的全部 handler。
// 并发安全；零值可用，但含锁，只能以指针传递。
type DirectBus struct {
	mu           sync.RWMutex
	subs         map[string][]directSub
	onDeadLetter DirectDeadLetterHandler
}

var (
	_ Bus                    = (*DirectBus)(nil)
	_ appkit.Subscriber      = (*DirectBus)(nil)
	_ appkit.NamedSubscriber = (*DirectBus)(nil)
)

// NewDirectBus 构造 DirectBus。
func NewDirectBus() *DirectBus { return &DirectBus{} }

// SetDeadLetterHandler 设置 Permanent 错误死信回调（可选）。
func (b *DirectBus) SetDeadLetterHandler(fn DirectDeadLetterHandler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onDeadLetter = fn
}

// Subscribe 追加 topic 的一个 handler。handler 必须幂等——通常用 Inbox 包装
// （部分 handler 失败导致 relay 重投时，已成功的 handler 靠 inbox 去重跳过）。
func (b *DirectBus) Subscribe(topic string, h appkit.EventHandler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subs == nil {
		b.subs = make(map[string][]directSub)
	}
	b.subs[topic] = append(b.subs[topic], directSub{handler: h})
}

// SubscribeNamed 以独立消费组名称订阅 topic。在单进程 DirectBus 下同样保证
// 失败的 handler 不会跳过其他命名消费者的执行，Permanent 错误直接回调死信钩子而不阻塞重投。
func (b *DirectBus) SubscribeNamed(name, topic string, h appkit.EventHandler, _ appkit.ConsumerOptions) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subs == nil {
		b.subs = make(map[string][]directSub)
	}
	b.subs[topic] = append(b.subs[topic], directSub{consumer: name, handler: h})
}

// Publish 逐个调用 evt.Topic 下的全部 handler。任一可重试错误即返回（聚合）错误，
// relay 因此不标记 published_at、稍后整体重投；Permanent 错误直接转交死信回调而
// 不阻塞其他消费者或无休止重投。无订阅者时返回 ErrNoSubscriber，防止 relay 把
// 没有实际投递的事件确认成功。
func (b *DirectBus) Publish(ctx context.Context, evt appkit.Event) error {
	b.mu.RLock()
	handlers := slices.Clone(b.subs[evt.Topic])
	dlq := b.onDeadLetter
	b.mu.RUnlock()
	if len(handlers) == 0 {
		return fmt.Errorf("%w: %q", ErrNoSubscriber, evt.Topic)
	}

	var errs []error
	for _, sub := range handlers {
		if err := sub.handler(ctx, evt); err != nil {
			if IsPermanent(err) {
				if dlq != nil {
					dlq(ctx, sub.consumer, evt, err)
				}
				continue
			}
			if sub.consumer != "" {
				errs = append(errs, fmt.Errorf("outbox: consumer %q 处理 topic %q 事件 %s 失败: %w", sub.consumer, evt.Topic, evt.ID, err))
			} else {
				errs = append(errs, fmt.Errorf("outbox: topic %q 的 handler 处理事件 %s 失败: %w", evt.Topic, evt.ID, err))
			}
		}
	}
	return errors.Join(errs...)
}
