package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

// DefaultTopic is the default event topic used by BusSink.
const DefaultTopic = "audit.event.v1"

// EventPublisher is the minimal publishing contract satisfied by outbox.Bus,
// outbox.Publisher, and external broker buses (such as natsbus.Bus).
type EventPublisher interface {
	Publish(ctx context.Context, evt appkit.Event) error
}

type noopSink struct{}

func (noopSink) Record(context.Context, Entry) error { return nil }

// NoopSink returns a Sink that discards all entries without error.
// Useful for benchmarks or explicit opt-out audit modes.
func NoopSink() Sink { return noopSink{} }

// BusSinkOption configures BusSink.
type BusSinkOption func(*BusSink)

// WithTopic overrides the event topic published by BusSink (default DefaultTopic).
func WithTopic(topic string) BusSinkOption {
	return func(s *BusSink) {
		if t := strings.TrimSpace(topic); t != "" {
			s.topic = t
		}
	}
}

// WithNow overrides the clock used by BusSink when stamping OccurredAt.
func WithNow(now func() time.Time) BusSinkOption {
	return func(s *BusSink) {
		if now != nil {
			s.now = now
		}
	}
}

type busEventPayload struct {
	At        time.Time `json:"at"`
	Partition string    `json:"partition,omitempty"`
	TenantID  string    `json:"tenant_id,omitempty"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	Entity    string    `json:"entity"`
	EntityID  string    `json:"entity_id,omitempty"`
	Before    any       `json:"before,omitempty"`
	After     any       `json:"after,omitempty"`
	Meta      any       `json:"meta,omitempty"`
}

// BusSink publishes audit entries as asynchronous appkit.Event records via an
// EventPublisher (such as NATS JetStream or DirectBus) instead of writing inside
// the primary database transaction.
type BusSink struct {
	pub   EventPublisher
	topic string
	now   func() time.Time
}

var _ Sink = (*BusSink)(nil)

// NewBusSink constructs a BusSink backed by pub.
func NewBusSink(pub EventPublisher, opts ...BusSinkOption) *BusSink {
	if pub == nil {
		panic("audit: NewBusSink 的 publisher 不能为 nil")
	}
	s := &BusSink{
		pub:   pub,
		topic: DefaultTopic,
		now:   time.Now,
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Record serializes e and publishes it to the configured EventPublisher.
// Unlike Recorder, BusSink does not require an active database transaction.
func (s *BusSink) Record(ctx context.Context, e Entry) error {
	if e.Actor == "" || e.Action == "" || e.Entity == "" {
		return apperr.InvalidArgument("审计记录缺少必填字段（actor/action/entity）")
	}
	callMeta := callctx.From(ctx)
	payload, err := json.Marshal(busEventPayload{
		At:        s.now().UTC(),
		Partition: callMeta.Partition,
		TenantID:  callMeta.TenantID,
		Actor:     e.Actor,
		Action:    e.Action,
		Entity:    e.Entity,
		EntityID:  e.EntityID,
		Before:    e.Before,
		After:     e.After,
		Meta:      e.Meta,
	})
	if err != nil {
		return fmt.Errorf("audit: 序列化事件载荷: %w", err)
	}
	meta := callctx.ToMap(callMeta, nil)
	return s.pub.Publish(ctx, appkit.Event{
		ID:      uuid.NewString(),
		Topic:   s.topic,
		Payload: payload,
		Meta:    meta,
	})
}
