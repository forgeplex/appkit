package natsbus

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/outbox"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

func TestStreamRoutesDefaultAndCustomStreams(t *testing.T) {
	defBus := New(Options{URL: "nats://localhost:4222", ConsumerGroup: "g1"})
	defCfgs := defBus.streamConfigs()
	if len(defCfgs) != 1 || defCfgs[0].Name != DefaultStreamName {
		t.Fatalf("expected single %s stream, got %+v", DefaultStreamName, defCfgs)
	}
	if got := defBus.subjectForTopic("transfer.intent.created.v1"); got != "appkit.events.transfer.intent.created.v1" {
		t.Fatalf("default subjectForTopic = %q", got)
	}

	routedBus := New(Options{
		URL:           "nats://localhost:4222",
		ConsumerGroup: "settlement",
		StreamRoutes: map[string]StreamSpec{
			"settlement.": {
				Name:            "APP_SETTLEMENT",
				MaxAge:          24 * time.Hour,
				WorkQueuePolicy: true,
			},
			"settlement.hot.": {
				Name:            "APP_SETTLEMENT_HOT",
				MaxAge:          12 * time.Hour,
				WorkQueuePolicy: true,
			},
			"audit.": {
				Name:   "APP_AUDIT",
				MaxAge: 168 * time.Hour,
			},
		},
	})

	cfgs := routedBus.streamConfigs()
	if len(cfgs) != 4 {
		t.Fatalf("expected 4 stream configs (default + 3 routed), got %d: %+v", len(cfgs), cfgs)
	}
	byName := make(map[string]jetstream.StreamConfig, len(cfgs))
	for _, c := range cfgs {
		byName[c.Name] = c
	}
	if byName[DefaultStreamName].Subjects[0] != "appkit.events.>" || byName[DefaultStreamName].Retention != jetstream.LimitsPolicy {
		t.Fatalf("unexpected default stream config: %+v", byName[DefaultStreamName])
	}
	if got := byName["APP_SETTLEMENT"].Subjects[0]; got != "appkit.events_stream.app_settlement.>" {
		t.Fatalf("APP_SETTLEMENT subject = %q, want appkit.events_stream.app_settlement.>", got)
	}
	if err := validateStreamConfigs(cfgs); err != nil {
		t.Fatalf("default routed stream configs should be disjoint: %v", err)
	}
	if byName["APP_SETTLEMENT"].Retention != jetstream.WorkQueuePolicy || byName["APP_SETTLEMENT"].MaxAge != 24*time.Hour {
		t.Fatalf("unexpected APP_SETTLEMENT config: %+v", byName["APP_SETTLEMENT"])
	}
	if byName["APP_SETTLEMENT_HOT"].Retention != jetstream.WorkQueuePolicy || byName["APP_SETTLEMENT_HOT"].MaxAge != 12*time.Hour {
		t.Fatalf("unexpected APP_SETTLEMENT_HOT config: %+v", byName["APP_SETTLEMENT_HOT"])
	}
	if byName["APP_AUDIT"].Retention != jetstream.LimitsPolicy || byName["APP_AUDIT"].MaxAge != 168*time.Hour {
		t.Fatalf("unexpected APP_AUDIT config: %+v", byName["APP_AUDIT"])
	}

	if sName, _ := routedBus.routeForTopic("settlement.hot.ma1.v1"); sName != "APP_SETTLEMENT_HOT" {
		t.Fatalf("routeForTopic(settlement.hot.ma1.v1) = %q, want APP_SETTLEMENT_HOT", sName)
	}
	if sName, _ := routedBus.routeForTopic("settlement.shard.00.v1"); sName != "APP_SETTLEMENT" {
		t.Fatalf("routeForTopic(settlement.shard.00.v1) = %q, want APP_SETTLEMENT", sName)
	}
	if sName, _ := routedBus.routeForTopic("merchant.created.v1"); sName != DefaultStreamName {
		t.Fatalf("routeForTopic(merchant.created.v1) = %q, want %s", sName, DefaultStreamName)
	}

	hotSubj := routedBus.subjectForTopic("settlement.hot.ma1.v1")
	if got := routedBus.topicFromSubject(hotSubj); got != "settlement.hot.ma1.v1" {
		t.Fatalf("topicFromSubject(%q) = %q", hotSubj, got)
	}

	grouped := routedBus.groupTopicsByStream([]string{
		"settlement.hot.ma1.v1",
		"settlement.shard.00.v1",
		"merchant.created.v1",
	})
	if len(grouped["APP_SETTLEMENT_HOT"]) != 1 || len(grouped["APP_SETTLEMENT"]) != 1 || len(grouped[DefaultStreamName]) != 1 {
		t.Fatalf("unexpected grouped topics: %+v", grouped)
	}
}

func TestSanitizeDurableAndBackoff(t *testing.T) {
	if got := sanitizeDurable("payout-worker.1"); got != "payout-worker_1" {
		t.Fatalf("sanitizeDurable = %q", got)
	}
	if got := sanitizeDurable("  "); got != "appkit-consumer" {
		t.Fatalf("sanitizeDurable empty = %q", got)
	}
	if d := computeBackoff(500*time.Millisecond, 5*time.Second, 0); d != 500*time.Millisecond {
		t.Fatalf("backoff(0) = %v", d)
	}
	if d := computeBackoff(500*time.Millisecond, 5*time.Second, 10); d != 5*time.Second {
		t.Fatalf("backoff(10) = %v, want 5s cap", d)
	}
}

func TestValidateStreamConfigsRejectsOverlap(t *testing.T) {
	overlapBus := New(Options{
		URL:           "nats://localhost:4222",
		ConsumerGroup: "overlap",
		StreamRoutes: map[string]StreamSpec{
			"audit.": {
				Name:          "APP_AUDIT",
				SubjectPrefix: "appkit.events.audit.",
			},
		},
	})
	if err := validateStreamConfigs(overlapBus.streamConfigs()); err == nil {
		t.Fatal("expected validateStreamConfigs to reject overlapping custom SubjectPrefix")
	}
	if err := overlapBus.Connect(context.Background()); err == nil {
		t.Fatal("expected Connect to fail fast on overlapping custom SubjectPrefix")
	}
}

func TestNATSBusLiveRoundTripAndRetry(t *testing.T) {
	url := cmp.Or(os.Getenv("TEST_NATS_URL"), os.Getenv("PSP_TEST_NATS_URL"))
	if url == "" {
		t.Skip("TEST_NATS_URL not set; skipping live NATS test")
	}

	stream := "APPKIT_TEST_" + time.Now().Format("150405")
	pubBus := New(Options{
		URL:           url,
		ConsumerGroup: "test-pub",
		StreamName:    stream,
		SubjectPrefix: "appkit.test." + time.Now().Format("150405") + ".",
	})
	subBus := New(Options{
		URL:           url,
		ConsumerGroup: "test-sub",
		StreamName:    stream,
		SubjectPrefix: pubBus.subjectPrefix,
		Concurrency:   4,
		BaseBackoff:   50 * time.Millisecond,
	})

	var attempts atomic.Int32
	doneCh := make(chan appkit.Event, 1)
	var once sync.Once
	subBus.Subscribe("invoice.paid.v1", func(_ context.Context, evt appkit.Event) error {
		if attempts.Add(1) == 1 {
			return errors.New("transient error")
		}
		once.Do(func() { doneCh <- evt })
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := pubBus.Connect(ctx); err != nil {
		t.Fatalf("pub connect: %v", err)
	}
	defer func() { _ = pubBus.Close(context.Background()) }()

	if err := subBus.Connect(ctx); err != nil {
		t.Fatalf("sub connect: %v", err)
	}
	defer func() { _ = subBus.Close(context.Background()) }()

	runCtx, cancelRun := context.WithCancel(ctx)
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- subBus.Run(runCtx)
	}()

	payload := json.RawMessage(`{"amount":"10.00"}`)
	if err := pubBus.Publish(ctx, appkit.Event{ID: "evt-1", Topic: "invoice.paid.v1", Payload: payload}); err != nil {
		t.Fatalf("publish: %v", err)
	}
	if err := pubBus.Publish(ctx, appkit.Event{ID: "evt-1", Topic: "invoice.paid.v1", Payload: payload}); err != nil {
		t.Fatalf("duplicate publish: %v", err)
	}

	select {
	case got := <-doneCh:
		if got.ID != "evt-1" || got.Topic != "invoice.paid.v1" {
			t.Fatalf("unexpected event: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for NATS JetStream delivery/retry")
	}

	_ = subBus.Drain(ctx)
	cancelRun()
	if err := <-runErrCh; err != nil {
		t.Fatalf("Run error: %v", err)
	}
}

type fakeJSMsg struct {
	subject      string
	data         []byte
	numDelivered uint64

	acked      bool
	naked      bool
	nakDelay   time.Duration
	termed     bool
	termReason string
}

func (m *fakeJSMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{NumDelivered: m.numDelivered}, nil
}
func (m *fakeJSMsg) Data() []byte                       { return m.data }
func (m *fakeJSMsg) Headers() nats.Header               { return nil }
func (m *fakeJSMsg) Subject() string                    { return m.subject }
func (m *fakeJSMsg) Reply() string                      { return "" }
func (m *fakeJSMsg) Ack() error                         { m.acked = true; return nil }
func (m *fakeJSMsg) DoubleAck(context.Context) error    { m.acked = true; return nil }
func (m *fakeJSMsg) Nak() error                         { m.naked = true; return nil }
func (m *fakeJSMsg) NakWithDelay(d time.Duration) error { m.naked = true; m.nakDelay = d; return nil }
func (m *fakeJSMsg) InProgress() error                  { return nil }
func (m *fakeJSMsg) Term() error                        { m.termed = true; return nil }
func (m *fakeJSMsg) TermWithReason(reason string) error {
	m.termed = true
	m.termReason = reason
	return nil
}

func TestNamedConsumersBuildIsolatedPlansAndDeadLetter(t *testing.T) {
	var dlqRecs []DeadLetterRecord
	bus := New(Options{
		URL:           "nats://localhost:4222",
		ConsumerGroup: "ops",
		Concurrency:   8,
		MaxDeliver:    5,
		AckWait:       30 * time.Second,
		OnDeadLetter: func(_ context.Context, rec DeadLetterRecord) {
			dlqRecs = append(dlqRecs, rec)
		},
	})
	bus.Subscribe("ops.legacy.v1", func(context.Context, appkit.Event) error { return nil })
	bus.SubscribeNamed("alert-email", "ops.alert.dispatch.email.v1", func(context.Context, appkit.Event) error {
		return outbox.Permanent(errors.New("invalid email recipient"))
	}, appkit.ConsumerOptions{Concurrency: 2, MaxRetries: 3, AckTimeout: 10 * time.Second})
	bus.SubscribeNamed("alert-telegram", "ops.alert.dispatch.telegram.v1", func(context.Context, appkit.Event) error {
		return errors.New("telegram 429 rate limited")
	}, appkit.ConsumerOptions{Concurrency: 4, MaxRetries: 2})

	plans := bus.buildConsumerPlans()
	if len(plans) != 3 {
		t.Fatalf("expected 3 isolated consumer plans, got %d", len(plans))
	}
	if plans[0].durable != "ops" || plans[0].concurrency != 8 {
		t.Fatalf("unexpected default plan: %+v", plans[0])
	}
	if plans[1].durable != "ops_alert-email" || plans[1].concurrency != 2 || plans[1].maxDeliver != 3 || plans[1].ackWait != 10*time.Second {
		t.Fatalf("unexpected email plan: %+v", plans[1])
	}
	if plans[2].durable != "ops_alert-telegram" || plans[2].concurrency != 4 || plans[2].maxDeliver != 2 {
		t.Fatalf("unexpected telegram plan: %+v", plans[2])
	}

	// 1) Permanent error on attempt 1 terminates immediately and emits DLQ.
	emailRaw, _ := json.Marshal(wireEnvelope{ID: "e-perm", Topic: "ops.alert.dispatch.email.v1", Payload: json.RawMessage(`{}`)})
	emailMsg := &fakeJSMsg{subject: "appkit.events.ops.alert.dispatch.email.v1", data: emailRaw, numDelivered: 1}
	bus.handleMsgForPlan(context.Background(), DefaultStreamName, plans[1], emailMsg)
	if !emailMsg.termed || emailMsg.naked {
		t.Fatalf("expected permanent error to Term immediately, got termed=%v naked=%v", emailMsg.termed, emailMsg.naked)
	}
	if len(dlqRecs) != 1 || dlqRecs[0].Reason != "permanent_error" || dlqRecs[0].ConsumerName != "alert-email" {
		t.Fatalf("unexpected DLQ records after permanent error: %+v", dlqRecs)
	}

	// 2) Transient error below maxDeliver schedules NakWithDelay without DLQ.
	tgRaw, _ := json.Marshal(wireEnvelope{ID: "e-tg", Topic: "ops.alert.dispatch.telegram.v1", Payload: json.RawMessage(`{}`)})
	tgMsg1 := &fakeJSMsg{subject: "appkit.events.ops.alert.dispatch.telegram.v1", data: tgRaw, numDelivered: 1}
	bus.handleMsgForPlan(context.Background(), DefaultStreamName, plans[2], tgMsg1)
	if !tgMsg1.naked || tgMsg1.termed || len(dlqRecs) != 1 {
		t.Fatalf("expected transient attempt 1 to NakWithDelay without DLQ, got naked=%v termed=%v dlq=%d", tgMsg1.naked, tgMsg1.termed, len(dlqRecs))
	}

	// 3) Transient error on final attempt (attempt == maxDeliver) emits DLQ and Terms.
	tgMsg2 := &fakeJSMsg{subject: "appkit.events.ops.alert.dispatch.telegram.v1", data: tgRaw, numDelivered: 2}
	bus.handleMsgForPlan(context.Background(), DefaultStreamName, plans[2], tgMsg2)
	if !tgMsg2.termed || len(dlqRecs) != 2 || dlqRecs[1].Reason != "max_deliveries_exhausted" || dlqRecs[1].ConsumerName != "alert-telegram" {
		t.Fatalf("expected exhausted attempt 2 to Term+DLQ, got termed=%v dlq=%+v", tgMsg2.termed, dlqRecs)
	}
}
