package httpserver

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/apperr"
)

// An HTTP transport may deliver headers concurrently with cancellation.
// Simulate both outcomes without racing timers against a TLS handshake.
func TestSSEHandshakeCancellation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		cause  error
		status int
		want   string
	}{
		{"live-invalid", nil, 200, apperr.CodeInvalidArgument},
		{"expired-empty", errSSECredentialExpired, 200, apperr.CodeUnauthenticated},
		{"expired-status", errSSECredentialExpired, 503, apperr.CodeUnauthenticated},
		{"deadline", context.DeadlineExceeded, 200, apperr.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			if tc.cause != nil {
				cancel(tc.cause)
			}
			response := &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(""))}
			defer response.Body.Close()
			if err := checkSSEHandshake(ctx, response, 1024); !apperr.Is(err, tc.want) {
				t.Fatalf("want %s, got %v", tc.want, err)
			}
		})
	}
}
