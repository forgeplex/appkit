package contract_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract"
)

// A panicking handler must not wedge the stream: OpenLocal's handler
// goroutine recovers the panic and finishes the session, so Recv/Close
// observe a terminal error promptly instead of hanging until the operation
// context times out.
func TestOpenLocalRecoversHandlerPanic(t *testing.T) {
	t.Parallel()
	s, err := contract.OpenLocal(context.Background(), "test", "Stream", contract.StreamConfig{
		MaxDuration:  2 * time.Second,
		CloseTimeout: time.Second,
	}, func(context.Context, contract.Stream[streamResponse, streamRequest]) error {
		panic("boom")
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err = s.Recv(ctx)
	if err == nil {
		t.Fatal("Recv after handler panic must return an error, got nil")
	}
	if errors.Is(err, io.EOF) {
		t.Fatal("panic must surface as an error, got io.EOF")
	}
	if !apperr.Is(err, apperr.CodeInternal) {
		t.Fatalf("panic error code = %s, want INTERNAL (a wedged session returns the context deadline instead)", apperr.From(err).Code())
	}
	if time.Since(start) > time.Second {
		t.Fatalf("Recv blocked for %s after panic, want a prompt terminal error", time.Since(start))
	}
	// Close must not hang after the panic.
	if err := s.Close(); err != nil {
		t.Fatalf("Close after panic: %v", err)
	}
}
