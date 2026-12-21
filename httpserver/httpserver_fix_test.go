package httpserver

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/forgeplex/appkit/callctx"
)

// DirectHeaders (and FallbackHeaders) are single-value IP headers: multiple
// values must not be silently picked via Header.Get (first-of-many). An
// ambiguous header is skipped so the request falls back to the checked XFF
// chain instead of trusting whichever value arrived first.
func TestDirectHeadersSkipsAmbiguousMultipleValues(t *testing.T) {
	t.Parallel()
	lb := netip.MustParsePrefix("10.0.0.0/8")
	var got netip.Addr
	h := ClientIPWithOptions(ClientIPOptions{
		TrustedProxies:    []netip.Prefix{lb},
		DirectHeaders:     []string{"X-Client-IP"},
		TrustForwardedFor: true,
		FallbackHeaders:   []string{"X-Real-IP"},
	})(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = callctx.ClientIP(r.Context())
	}))

	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.9:1234"
	req.Header.Add("X-Client-IP", "1.2.3.4")
	req.Header.Add("X-Client-IP", "5.6.7.8")
	req.Header.Set("X-Real-IP", "203.0.113.44")
	h.ServeHTTP(httptest.NewRecorder(), req)

	if want := netip.MustParseAddr("203.0.113.44"); got != want {
		t.Fatalf("got %v, want fallback %v (ambiguous direct header must be skipped)", got, want)
	}
}

// A single valid direct header value is still trusted.
func TestDirectHeadersTrustsSingleValidValue(t *testing.T) {
	t.Parallel()
	lb := netip.MustParsePrefix("10.0.0.0/8")
	var got netip.Addr
	h := ClientIPWithOptions(ClientIPOptions{
		TrustedProxies:    []netip.Prefix{lb},
		DirectHeaders:     []string{"X-Client-IP"},
		TrustForwardedFor: false,
	})(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = callctx.ClientIP(r.Context())
	}))

	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.RemoteAddr = "10.0.0.9:1234"
	req.Header.Set("X-Client-IP", "198.51.100.23")
	h.ServeHTTP(httptest.NewRecorder(), req)

	if want := netip.MustParseAddr("198.51.100.23"); got != want {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// statusWriter must not record interim 1xx statuses (e.g. 103 Early Hints) as
// the final status: the final status is the first final (>= 200) WriteHeader.
func TestStatusWriterIgnoresInterimStatus(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	w := &statusWriter{ResponseWriter: rec}
	w.WriteHeader(103) // interim: must not become the final status
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("body"))
	if w.status != http.StatusOK {
		t.Fatalf("recorded status = %d, want %d (103 must not be final)", w.status, http.StatusOK)
	}
}
