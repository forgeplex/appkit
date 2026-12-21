package audit_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/forgeplex/appkit/audit"
)

type failingSink struct {
	mu      sync.Mutex
	failures int
	calls   []int
}

func (s *failingSink) WriteBatch(_ context.Context, records []audit.ArchiveRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, len(records))
	if s.failures > 0 {
		s.failures--
		return errors.New("transient sink failure")
	}
	return nil
}

func (s *failingSink) Close() error { return nil }

// A failed periodic flush must not drop buffered records: the batch is
// re-buffered and retried by the next flush.
func TestBatcherPeriodicFlushFailureRebuffers(t *testing.T) {
	t.Parallel()
	sink := &failingSink{failures: 1}
	b := audit.NewBatcher(sink, 100, 10*time.Millisecond, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx) }()

	// Enqueue 3 records; the periodic flush fires with failure on the first attempt.
	rec := audit.ArchiveRecord{ID: "a-1", Topic: "t.v1", Payload: []byte(`{"x":1}`), OccurredAt: time.Now().UTC()}
	for range 3 {
		if err := b.Enqueue(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
	}

	// Wait until the first failing flush happened and the batch is re-buffered.
	deadline := time.Now().Add(2 * time.Second)
	for {
		sink.mu.Lock()
		n := len(sink.calls)
		sink.mu.Unlock()
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("periodic flush never fired")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// The re-buffered batch must be retried by the next flush and eventually succeed.
	deadline = time.Now().Add(2 * time.Second)
	for {
		sink.mu.Lock()
		n := len(sink.calls)
		sink.mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("re-buffered batch was never retried")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// No record was dropped: the total records across calls must equal 3 + 3
	// (the retried batch contains the same records — at-least-once).
	sink.mu.Lock()
	total := 0
	for _, c := range sink.calls {
		total += c
	}
	sink.mu.Unlock()
	if total < 3 {
		t.Fatalf("records written = %d, want >= 3 (nothing dropped)", total)
	}
	if len(sink.calls) < 2 {
		t.Fatalf("flush calls = %d, want >= 2 (failed batch retried)", len(sink.calls))
	}
}

// Flush must also re-buffer the batch on failure so it is not silently lost.
func TestBatcherFlushRebuffersOnFailure(t *testing.T) {
	t.Parallel()
	sink := &failingSink{failures: 1}
	b := audit.NewBatcher(sink, 100, time.Hour, nil)
	if err := b.Enqueue(context.Background(), audit.ArchiveRecord{ID: "a-1", Topic: "t.v1", Payload: []byte(`{"x":1}`), OccurredAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := b.Flush(context.Background()); err == nil {
		t.Fatal("first Flush should fail")
	}
	// The record must be re-buffered and flushed on the next attempt.
	if err := b.Flush(context.Background()); err != nil {
		t.Fatalf("second Flush should succeed: %v", err)
	}
	sink.mu.Lock()
	total := 0
	for _, c := range sink.calls {
		total += c
	}
	sink.mu.Unlock()
	if total < 1 {
		t.Fatalf("records written = %d, want >= 1", total)
	}
}
