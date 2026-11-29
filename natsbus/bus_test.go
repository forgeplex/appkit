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
