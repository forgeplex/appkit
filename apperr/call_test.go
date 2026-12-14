package apperr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
)

func TestCallInterrupted(t *testing.T) {
	rejected := New("REJECTED", 409, "conflict")
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"success", nil, false},
		{"business rejection", rejected, false},
		{"code without local cause", New(CodeUnavailable, 503, "unavailable"), false},
		{"unknown", errors.New("connection reset by peer"), false},
		{"wrapped cancellation", fmt.Errorf("call: %w", context.Canceled), true},
		{"deadline", context.DeadlineExceeded, true},
		{"lost response", io.EOF, true},
		{"partial response", fmt.Errorf("reply: %w", io.ErrUnexpectedEOF), true},
		{"network error", &net.OpError{Op: "read", Net: "tcp", Err: net.ErrClosed}, true},
		{"preserved local cause", rejected.WithCause(io.ErrUnexpectedEOF), true},
		{"joined causes", errors.Join(rejected, &net.DNSError{IsTimeout: true}), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := CallInterrupted(tc.err); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
