package httpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func hasVaryToken(h http.Header, token string) bool {
	for _, v := range h.Values("Vary") {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func TestCORSDynamicAllowOrigin(t *testing.T) {
	t.Parallel()

	allowed := "https://app.example.com"
	h := CORS(CORSPolicy{
		AllowOrigin: func(_ *http.Request, origin string) bool {
			return origin == allowed
		},
		AllowCredentials:          true,
		RejectDisallowedPreflight: true,
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	t.Run("allowed origin echoed with credentials and Vary", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
		req.Header.Set("Origin", allowed)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != allowed {
			t.Fatalf("ACAO = %q, want %q", got, allowed)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
			t.Fatalf("ACAC = %q, want true", got)
		}
		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != headerRequestID {
			t.Fatalf("ACEH = %q, want %q", got, headerRequestID)
		}
		if !hasVaryToken(rec.Header(), "Origin") {
			t.Fatalf("missing Vary: Origin, got %v", rec.Header().Values("Vary"))
		}
	})

	t.Run("disallowed origin receives no CORS headers", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", nil)
		req.Header.Set("Origin", "https://evil.example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("disallowed origin should not receive ACAO, got %q", got)
		}
		if !hasVaryToken(rec.Header(), "Origin") {
			t.Fatalf("disallowed response should still set Vary: Origin, got %v", rec.Header().Values("Vary"))
		}
	})

	t.Run("no Origin header still sets Vary: Origin", func(t *testing.T) {
		t.Parallel()
		req := httptest.NewRequest(http.MethodGet, "/oauth/jwks", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("unexpected ACAO without Origin")
		}
		if !hasVaryToken(rec.Header(), "Origin") {
			t.Fatalf("expected Vary: Origin for origin-dependent policy")
		}
	})

	t.Run("CRLF injection in Origin is rejected", func(t *testing.T) {
		t.Parallel()
		permissive := CORS(CORSPolicy{
			AllowOrigin: func(_ *http.Request, _ string) bool { return true },
		})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set("Origin", "https://app.example.com\r\nX-Injected: 1")
		rec := httptest.NewRecorder()
		permissive.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("malformed Origin must be rejected, got %q", got)
		}
	})
}

func TestCORSPreflight(t *testing.T) {
	t.Parallel()

	allowed := "https://app.example.com"

	t.Run("allowed preflight returns 204 with Vary headers", func(t *testing.T) {
		t.Parallel()
		called := false
		h := CORS(CORSPolicy{
			AllowedOrigins:   []string{allowed},
			AllowedMethods:   []string{http.MethodGet, http.MethodPost, http.MethodPatch},
			AllowedHeaders:   []string{"Authorization", "Content-Type", "X-Custom"},
			ExposedHeaders:   []string{"X-Request-Id", "X-Trace-Id"},
			AllowCredentials: true,
			MaxAge:           5 * time.Minute,
		})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodOptions, "/api/items", nil)
		req.Header.Set("Origin", allowed)
		req.Header.Set("Access-Control-Request-Method", http.MethodPatch)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if called {
			t.Fatal("preflight must not invoke downstream handler")
		}
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != allowed {
			t.Fatalf("ACAO = %q, want %q", got, allowed)
		}
		if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "GET, POST, PATCH" {
			t.Fatalf("ACAM = %q", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Headers"); got != "Authorization, Content-Type, X-Custom" {
			t.Fatalf("ACAH = %q", got)
		}
		if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "X-Request-Id, X-Trace-Id" {
			t.Fatalf("ACEH = %q", got)
		}
		if got := rec.Header().Get("Access-Control-Max-Age"); got != "300" {
			t.Fatalf("Max-Age = %q, want 300", got)
		}
		for _, tok := range []string{"Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers"} {
			if !hasVaryToken(rec.Header(), tok) {
				t.Errorf("missing Vary token %q in %v", tok, rec.Header().Values("Vary"))
			}
		}
	})

	t.Run("disallowed preflight rejected with 403 when configured", func(t *testing.T) {
		t.Parallel()
		called := false
		h := CORS(CORSPolicy{
			AllowedOrigins:            []string{allowed},
			RejectDisallowedPreflight: true,
		})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodOptions, "/api/items", nil)
		req.Header.Set("Origin", "https://evil.example.com")
		req.Header.Set("Access-Control-Request-Method", http.MethodPost)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if called {
			t.Fatal("rejected preflight must not invoke downstream handler")
		}
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("rejected preflight must not set ACAO")
		}
		if !hasVaryToken(rec.Header(), "Origin") {
			t.Fatalf("rejected preflight must set Vary: Origin")
		}
	})

	t.Run("disallowed preflight falls through without CORS headers when RejectDisallowedPreflight is false", func(t *testing.T) {
		t.Parallel()
		called := false
		h := CORS(CORSPolicy{
			AllowedOrigins: []string{allowed},
		})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusMethodNotAllowed)
		}))

		req := httptest.NewRequest(http.MethodOptions, "/api/items", nil)
		req.Header.Set("Origin", "https://evil.example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if !called {
			t.Fatal("expected passthrough to downstream handler")
		}
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("disallowed preflight must not set ACAO")
		}
	})
}

func TestCORSWildcardAndCredentialsSafety(t *testing.T) {
	t.Parallel()

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	t.Run("wildcard without credentials emits star and Vary Origin", func(t *testing.T) {
		t.Parallel()
		h := CORS(CORSPolicy{AllowedOrigins: []string{"*"}})(okHandler)

		// With Origin header.
		req := httptest.NewRequest(http.MethodGet, "/public", nil)
		req.Header.Set("Origin", "https://any.example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Fatalf("ACAO = %q, want *", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Fatalf("wildcard must not set Allow-Credentials, got %q", got)
		}
		if !hasVaryToken(rec.Header(), "Origin") {
			t.Fatalf("wildcard response with Origin must set Vary: Origin, got %v", rec.Header().Values("Vary"))
		}

		// Without Origin header.
		noOriginRec := httptest.NewRecorder()
		h.ServeHTTP(noOriginRec, httptest.NewRequest(http.MethodGet, "/public", nil))
		if got := noOriginRec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("no-Origin response should omit ACAO, got %q", got)
		}
		if !hasVaryToken(noOriginRec.Header(), "Origin") {
			t.Fatalf("wildcard response without Origin must set Vary: Origin, got %v", noOriginRec.Header().Values("Vary"))
		}
	})

	t.Run("wildcard with AllowCredentials is ignored", func(t *testing.T) {
		t.Parallel()
		h := CORS(CORSPolicy{
			AllowedOrigins:   []string{"*"},
			AllowCredentials: true,
		})(okHandler)
		req := httptest.NewRequest(http.MethodGet, "/private", nil)
		req.Header.Set("Origin", "https://evil.example.com")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("wildcard with AllowCredentials must not allow arbitrary origin, got %q", got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
			t.Fatalf("unexpected Allow-Credentials = %q", got)
		}
	})
}

func TestCORSPreservesExistingVaryWithoutDuplication(t *testing.T) {
	t.Parallel()

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Accept-Encoding, Origin")
		CORS(CORSPolicy{AllowedOrigins: []string{"https://app.example.com"}})(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}),
		).ServeHTTP(w, r)
	})

	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Origin", "https://app.example.com")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	count := 0
	for _, v := range rec.Header().Values("Vary") {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "Origin") {
				count++
			}
		}
	}
	if count != 1 {
		t.Fatalf("expected Origin once in Vary, got %v", rec.Header().Values("Vary"))
	}
}
