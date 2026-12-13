package genfixture

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/forgeplex/appkit/apperr"
)

func TestUnaryBoundsDecodedResponse(t *testing.T) {
	const limit = 4 << 20
	// Both the full body and the first 4 MiB are valid JSON.
	payload := `{"message":"ok"}`
	var attempts atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Encoding", "gzip")
		zipped := gzip.NewWriter(w)
		_, err := io.WriteString(zipped, payload+strings.Repeat(" ", limit+1-len(payload)))
		if err != nil {
			t.Error(err)
		}
		if err := zipped.Close(); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	reply, err := secureClientFor(t, server, nil).Greet(t.Context(), GreetRequest{Name: "test"})
	if reply != (GreetReply{}) || !apperr.Is(err, "CONTRACT_RESPONSE_TOO_LARGE") || attempts.Load() != 1 {
		t.Fatalf("Greet() = %+v, %v, attempts = %d", reply, err, attempts.Load())
	}
}
