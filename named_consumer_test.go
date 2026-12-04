package appkit_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
)

type spyNamedBus struct {
	plain []string
	named []struct {
		name  string
		topic string
		opts  appkit.ConsumerOptions
	}
}

func (b *spyNamedBus) Subscribe(topic string, _ appkit.EventHandler) {
	b.plain = append(b.plain, topic)
}

func (b *spyNamedBus) SubscribeNamed(name, topic string, _ appkit.EventHandler, opts appkit.ConsumerOptions) {
	b.named = append(b.named, struct {
		name  string
		topic string
		opts  appkit.ConsumerOptions
	}{name: name, topic: topic, opts: opts})
}

type spyPlainOnlyBus struct {
	topics []string
}

func (b *spyPlainOnlyBus) Subscribe(topic string, _ appkit.EventHandler) {
	b.topics = append(b.topics, topic)
}

func TestNamedConsumerSubscribesWithIsolationAndRejectsPlainBus(t *testing.T) {
	mod := appkit.ModuleFunc("alerts", func(reg *appkit.Registry) error {
		reg.Consumer("legacy.event.v1", func(context.Context, appkit.Event) error { return nil })
		reg.NamedConsumer("alert-email", "ops.alert.dispatch.email.v1",
			func(context.Context, appkit.Event) error { return nil },
			appkit.ConsumerOptions{Concurrency: 4, MaxRetries: 5, AckTimeout: 15 * time.Second},
		)
		reg.NamedConsumer("alert-telegram", "ops.alert.dispatch.telegram.v1",
			func(context.Context, appkit.Event) error { return nil },
			appkit.ConsumerOptions{Concurrency: 2},
		)
		return nil
	})

	namedBus := &spyNamedBus{}
	app := appkit.New(
		[]appkit.Module{mod},
		appkit.Security(appkit.SecurityDisabled),
		appkit.Headless(),
		appkit.Bus(namedBus),
	)
	running, err := app.Start(context.Background())
	if err != nil {
		t.Fatalf("Start with NamedSubscriber: %v", err)
	}
	_ = running.Shutdown(context.Background())

	if len(namedBus.plain) != 1 || namedBus.plain[0] != "legacy.event.v1" {
		t.Fatalf("unexpected plain subscriptions: %+v", namedBus.plain)
	}
	if len(namedBus.named) != 2 {
		t.Fatalf("expected 2 named subscriptions, got %+v", namedBus.named)
	}
	if namedBus.named[0].name != "alert-email" || namedBus.named[0].opts.Concurrency != 4 || namedBus.named[0].opts.MaxRetries != 5 || namedBus.named[0].opts.AckTimeout != 15*time.Second {
		t.Fatalf("unexpected first named sub: %+v", namedBus.named[0])
	}
	if namedBus.named[1].name != "alert-telegram" || namedBus.named[1].opts.Concurrency != 2 {
		t.Fatalf("unexpected second named sub: %+v", namedBus.named[1])
	}

	plainBus := &spyPlainOnlyBus{}
	appPlain := appkit.New(
		[]appkit.Module{mod},
		appkit.Security(appkit.SecurityDisabled),
		appkit.Headless(),
		appkit.Bus(plainBus),
	)
	running2, err := appPlain.Start(context.Background())
	if err == nil {
		_ = running2.Shutdown(context.Background())
		t.Fatal("Start with plain Subscriber should fail fast for NamedConsumer")
	}
	if !strings.Contains(err.Error(), "NamedSubscriber") {
		t.Fatalf("expected error mentioning NamedSubscriber, got: %v", err)
	}
	if len(plainBus.topics) != 1 || plainBus.topics[0] != "legacy.event.v1" {
		t.Fatalf("expected only legacy plain consumer subscribed before failure, got %+v", plainBus.topics)
	}
}
