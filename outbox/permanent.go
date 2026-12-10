package outbox

import (
	"errors"
	"maps"
	"strings"

	"github.com/forgeplex/appkit"
)

const (
	// MetaEventKey 是与具体消息中间件无关的保序/分区键元数据名：
	// Kafka 适配器可将其作为 Partition Key，NATS 适配器可用于分片或追踪。
	MetaEventKey = "event_key"
	// MetaOccurredAt 记录业务事件发生时刻（RFC3339Nano UTC）。
	MetaOccurredAt = "occurred_at"
	// MetaSourceModule 记录产生该事件的来源模块/域名称。
	MetaSourceModule = "source_module"
)

type permanentError struct {
	err error
}

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent 将事件处理错误标记为不可重试的永久错误（如非法载荷、模板缺失、
// 业务语义冲突）。消息总线适配器收到该错误后应立即终止重试并转入死信队列
// （NATS 执行 Term + DLQ，Kafka 执行 DLQ + Commit Offset），避免毒丸消息卡死消费。
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	if IsPermanent(err) {
		return err
	}
	return permanentError{err: err}
}

// IsPermanent 判断错误链中是否包含 Permanent 标记。
func IsPermanent(err error) bool {
	if err == nil {
		return false
	}
	var target permanentError
	return errors.As(err, &target)
}

// WithEventKey 返回一份携带 MetaEventKey 的事件浅拷贝，用于向底层消息总线
// 表达保序/分区路由键，而不破坏原始事件的 Meta map。
func WithEventKey(evt appkit.Event, key string) appkit.Event {
	key = strings.TrimSpace(key)
	if key == "" {
		return evt
	}
	meta := maps.Clone(evt.Meta)
	if meta == nil {
		meta = make(map[string]string, 1)
	}
	meta[MetaEventKey] = key
	evt.Meta = meta
	return evt
}

// EventKey 读取事件携带的保序/分区键；未设置时返回空字符串。
func EventKey(evt appkit.Event) string {
	if evt.Meta == nil {
		return ""
	}
	return strings.TrimSpace(evt.Meta[MetaEventKey])
}
