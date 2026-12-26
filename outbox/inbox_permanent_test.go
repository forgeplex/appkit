package outbox_test

import (
	"context"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
)

func TestInboxMissingEventIDIsPermanent(t *testing.T) {
	// The envelope must be rejected before opening a transaction.
	handler := outbox.InboxWithTransactor(nil, pgtx.New(nil), "test", "consumer", func(context.Context, appkit.Event) error {
		t.Fatal("missing ID reached the consumer")
		return nil
	})
	bus := outbox.NewDirectBus()
	bus.SubscribeNamed("consumer", "t.v1", handler, appkit.ConsumerOptions{})
	deadLetters := 0
	bus.SetDeadLetterHandler(func(_ context.Context, consumer string, evt appkit.Event, err error) {
		deadLetters++
		if consumer != "consumer" || evt.Topic != "t.v1" || !outbox.IsPermanent(err) || !apperr.Is(err, apperr.CodeInvalidArgument) {
			t.Errorf("unexpected dead letter: %s %s %v", consumer, evt.Topic, err)
		}
	})
	if err := bus.Publish(t.Context(), appkit.Event{Topic: "t.v1"}); err != nil {
		t.Fatalf("unexpected retry: %v", err)
	}
	if deadLetters != 1 {
		t.Fatalf("got %d dead letters, want 1", deadLetters)
	}
}
