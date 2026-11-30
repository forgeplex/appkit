package outbox_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/outbox"
)

func TestPermanentErrorAndEventKey(t *testing.T) {
	if outbox.Permanent(nil) != nil {
		t.Fatal("Permanent(nil) must return nil")
	}
	if outbox.IsPermanent(nil) {
		t.Fatal("IsPermanent(nil) must be false")
	}

	base := errors.New("invalid payload")
	perm := outbox.Permanent(base)
	if !outbox.IsPermanent(perm) {
		t.Fatal("expected IsPermanent(perm) == true")
	}
	wrapped := fmt.Errorf("outer: %w", perm)
	if !outbox.IsPermanent(wrapped) {
		t.Fatal("expected IsPermanent on wrapped error == true")
	}
	if !errors.Is(wrapped, base) {
		t.Fatal("expected errors.Is to unwrap base error")
	}

	orig := appkit.Event{ID: "e1", Topic: "t.v1", Meta: map[string]string{"partition": "demo"}}
	keyed := outbox.WithEventKey(orig, "tenant-1:acct-2")
	if outbox.EventKey(keyed) != "tenant-1:acct-2" {
		t.Fatalf("EventKey = %q", outbox.EventKey(keyed))
	}
	if outbox.EventKey(orig) != "" {
		t.Fatalf("orig meta was mutated: %+v", orig.Meta)
	}
}

func TestDirectBusNamedConsumerAndPermanentDeadLetter(t *testing.T) {
	bus := outbox.NewDirectBus()
	var dlqConsumer string
	var dlqEventID string
	bus.SetDeadLetterHandler(func(_ context.Context, consumer string, evt appkit.Event, _ error) {
		dlqConsumer = consumer
		dlqEventID = evt.ID
	})

	var okCalled bool
	bus.SubscribeNamed("bad-channel", "ops.alert.v1", func(context.Context, appkit.Event) error {
		return outbox.Permanent(errors.New("bad template"))
	}, appkit.ConsumerOptions{})
	bus.SubscribeNamed("good-channel", "ops.alert.v1", func(context.Context, appkit.Event) error {
		okCalled = true
		return nil
	}, appkit.ConsumerOptions{})

	if err := bus.Publish(context.Background(), appkit.Event{ID: "evt-perm-1", Topic: "ops.alert.v1"}); err != nil {
		t.Fatalf("Permanent error should be dead-lettered rather than retried endlessly, got err: %v", err)
	}
	if !okCalled {
		t.Fatal("good-channel handler was not called")
	}
	if dlqConsumer != "bad-channel" || dlqEventID != "evt-perm-1" {
		t.Fatalf("unexpected DLQ record: consumer=%q event=%q", dlqConsumer, dlqEventID)
	}
}
