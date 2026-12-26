package audit_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/forgeplex/appkit/audit"
)

type retrySink struct {
	attempts []time.Time
	stored   []string
}

func (s *retrySink) Close() error { return nil }
func (s *retrySink) WriteBatch(_ context.Context, rows []audit.ArchiveRecord) error {
	s.attempts = append(s.attempts, time.Now())
	if len(s.attempts) == 1 {
		return errors.New("temporary sink failure")
	}
	for _, r := range rows {
		s.stored = append(s.stored, r.ID)
	}
	return nil
}

func TestBatcherManualRetry(t *testing.T) {
	sink := new(retrySink)
	b := audit.NewBatcher(sink, 10, time.Hour, nil)
	if err := b.Enqueue(t.Context(), audit.ArchiveRecord{ID: "r1"}); err != nil {
		t.Fatal(err)
	}
	if err := b.Flush(t.Context()); err == nil {
		t.Fatal("expected initial failure")
	}
	if err := b.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(sink.stored) != 1 || sink.stored[0] != "r1" {
		t.Fatalf("successful Flush after failure: attempts=%d, stored=%v, want [r1]", len(sink.attempts), sink.stored)
	}
}

func TestBatcherPeriodicRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := new(retrySink)
		b := audit.NewBatcher(sink, 10, time.Second, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		if err := b.Enqueue(ctx, audit.ArchiveRecord{ID: "r2"}); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- b.Run(ctx) }()
		time.Sleep(2500 * time.Millisecond)
		synctest.Wait()
		if len(sink.stored) != 1 || sink.stored[0] != "r2" {
			t.Errorf("after two ticks: attempts=%d, stored=%v, want [r2]", len(sink.attempts), sink.stored)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestBatcherBackpressureAndOrderedRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := new(retrySink)
		b := audit.NewBatcher(sink, 1, time.Second, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- b.Run(ctx) }()
		for _, id := range []string{"a", "b", "c", "d", "e"} {
			if err := b.Enqueue(ctx, audit.ArchiveRecord{ID: id}); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		// The first batch is pending, and the four queue slots are full.
		deadline, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		defer stop()
		if err := b.Enqueue(deadline, audit.ArchiveRecord{ID: "overflow"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected backpressure, got %v", err)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(sink.stored, []string{"a", "b", "c", "d", "e"}) || len(sink.attempts) != 6 {
			t.Fatalf("attempts %d, stored %v", len(sink.attempts), sink.stored)
		}
		if gap := sink.attempts[1].Sub(sink.attempts[0]); gap != time.Second {
			t.Fatalf("unexpected retry interval %v", gap)
		}
	})
}

func TestBatcherShutdownFailureCanBeRetried(t *testing.T) {
	sink := new(retrySink)
	b := audit.NewBatcher(sink, 10, time.Hour, nil)
	if err := b.Enqueue(t.Context(), audit.ArchiveRecord{ID: "last"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := b.Run(ctx); err == nil {
		t.Fatal("shutdown lost the write error")
	}
	if err := b.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sink.stored, []string{"last"}) {
		t.Fatalf("stored %v", sink.stored)
	}
}
