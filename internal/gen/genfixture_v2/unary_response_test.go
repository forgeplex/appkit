package fixturev2

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract"
)

func TestUnaryBoundsProblemBeforeRetry(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusServiceUnavailable)
		if _, err := io.WriteString(w, "{}"+strings.Repeat(" ", (4<<20)-1)); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client, err := NewSecureClientV2(server.URL, contract.SecureClientOptions{
		Audience:   "fixture",
		HTTPClient: server.Client(),
		Credentials: contract.ServiceCredentialProviderFunc(func(context.Context, contract.ServiceScope) (contract.ServiceCredential, error) {
			return contract.ServiceCredential{Token: "test", ExpiresAt: time.Now().Add(time.Minute)}, nil
		}),
	}, TimeoutsV2{})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := client.Ping(t.Context(), PingRequestV2{Name: "test"})
	if reply != (PingResponseV2{}) || !apperr.Is(err, "CONTRACT_RESPONSE_TOO_LARGE") || attempts.Load() != 1 {
		t.Fatalf("Ping() = %+v, %v, attempts = %d", reply, err, attempts.Load())
	}
}
