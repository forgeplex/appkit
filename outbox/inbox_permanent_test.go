package outbox_test

import (
	"context"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
)

// A missing event ID cannot be deduplicated and retrying will never help, so
// the error must be non-retriable (Permanent) — the bus must dead-letter it
// instead of re-delivering it forever.
func TestInboxMissingEventIDIsPermanent(t *testing.T) {
	t.Parallel()
	// Invoke the consumer without a real transactor: the ID check happens
	// before the transaction boundary, so no DB is needed.
	handler := outbox.InboxWithTransactor(nil, pgtx.New(nil), "test", "consumer", func(context.Context, appkit.Event) error {
		t.Fatal("next must not be called for a missing event ID")
		return nil
	})
	err := handler(context.Background(), appkit.Event{Topic: "t.v1"})
	if err == nil {
		t.Fatal("expected an error for a missing event ID")
	}
	if !outbox.IsPermanent(err) {
		t.Fatalf("error must be Permanent (non-retriable), got %T: %v", err, err)
	}
}
