package httpserver

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSecurityHeadersDefaults(t *testing.T) {
	t.Parallel()

	h := SecurityHeaders(SecurityHeadersOptions{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))

	want := map[string]string{
		"X-Content-Type-Options":  DefaultContentTypeOptions,
		"X-Frame-Options":         DefaultFrameOptions,
		"Referrer-Policy":         DefaultReferrerPolicy,
		"Content-Security-Policy": DefaultContentSecurityPolicy,
		"Permissions-Policy":      DefaultPermissionsPolicy,
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("header %s = %q, want %q", k, got, v)
		}
	}
	if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("HSTS should be omitted by default, got %q", got)
	}
}

func TestSecurityHeadersHSTS(t *testing.T) {
	t.Parallel()

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	t.Run("EnableHSTS emits header even without direct TLS", func(t *testing.T) {
		t.Parallel()
		h := SecurityHeaders(SecurityHeadersOptions{EnableHSTS: true})(okHandler)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
		if got := rec.Header().Get("Strict-Transport-Security"); got != DefaultHSTS {
			t.Fatalf("HSTS = %q, want %q", got, DefaultHSTS)
		}
	})

	t.Run("AutoHSTS emits only on TLS requests", func(t *testing.T) {
		t.Parallel()
		h := SecurityHeaders(SecurityHeadersOptions{
			AutoHSTS:   true,
			HSTSHeader: "max-age=63072000; includeSubDomains; preload",
		})(okHandler)

		plainRec := httptest.NewRecorder()
		h.ServeHTTP(plainRec, httptest.NewRequest(http.MethodGet, "http://example.com/x", nil))
		if got := plainRec.Header().Get("Strict-Transport-Security"); got != "" {
			t.Fatalf("HTTP request should not receive HSTS, got %q", got)
		}

		tlsReq := httptest.NewRequest(http.MethodGet, "https://example.com/x", nil)
		tlsReq.TLS = &tls.ConnectionState{}
		tlsRec := httptest.NewRecorder()
		h.ServeHTTP(tlsRec, tlsReq)
		want := "max-age=63072000; includeSubDomains; preload"
		if got := tlsRec.Header().Get("Strict-Transport-Security"); got != want {
			t.Fatalf("TLS request HSTS = %q, want %q", got, want)
		}
	})
}

func TestSecurityHeadersCustomAndDisable(t *testing.T) {
	t.Parallel()

	h := SecurityHeaders(SecurityHeadersOptions{
		ContentTypeOptions:       "nosniff",
		FrameOptions:             "SAMEORIGIN",
		ReferrerPolicy:           "strict-origin-when-cross-origin",
		DisableCSP:               true,
		DisablePermissionsPolicy: true,
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/page", nil))

	if got := rec.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Errorf("X-Frame-Options = %q, want SAMEORIGIN", got)
	}
	if got := rec.Header().Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
		t.Errorf("Referrer-Policy = %q, want strict-origin-when-cross-origin", got)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != "" {
		t.Errorf("CSP should be disabled, got %q", got)
	}
	if got := rec.Header().Get("Permissions-Policy"); got != "" {
		t.Errorf("Permissions-Policy should be disabled, got %q", got)
	}
}

func TestSecurityHeadersDownstreamOverride(t *testing.T) {
	t.Parallel()

	customCSP := "default-src 'self'; frame-ancestors 'none'"
	h := SecurityHeaders(SecurityHeadersOptions{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Security-Policy", customCSP)
		w.WriteHeader(http.StatusOK)
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if got := rec.Header().Get("Content-Security-Policy"); got != customCSP {
		t.Fatalf("downstream CSP override = %q, want %q", got, customCSP)
	}
}
