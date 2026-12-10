package httpserver

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRedactQueryHidesDefaults(t *testing.T) {
	t.Parallel()

	q := url.Values{
		"code":          {"the-authorization-code"},
		"code_verifier": {"the-pkce-verifier"},
		"token":         {"the-generic-token"},
		"access_token":  {"the-access-token"},
		"refresh_token": {"the-refresh-token"},
		"id_token":      {"the-id-token"},
		"id_token_hint": {"the-id-token-hint"},
		"client_secret": {"the-client-secret"},
		"password":      {"the-password"},
		"secret":        {"the-secret"},
		"api_key":       {"the-api-key"},
		"state":         {"the-state-value"},
		"nonce":         {"the-nonce-value"},
		"assertion":     {"the-saml-assertion"},
		"client_id":     {"public-client-id"},
		"redirect_uri":  {"https://app.example.com/cb"},
	}

	got := RedactQuery(q.Encode())

	leaks := []string{
		"the-authorization-code", "the-pkce-verifier", "the-generic-token",
		"the-access-token", "the-refresh-token", "the-id-token",
		"the-id-token-hint", "the-client-secret", "the-password",
		"the-secret", "the-api-key", "the-state-value",
		"the-nonce-value", "the-saml-assertion",
	}
	for _, secret := range leaks {
		if strings.Contains(got, secret) {
			t.Errorf("sensitive value %q leaked into redacted query: %s", secret, got)
		}
	}

	if !strings.Contains(got, "client_id=public-client-id") {
		t.Errorf("client_id should be preserved: %s", got)
	}
	if !strings.Contains(got, "redirect_uri=https://app.example.com/cb") {
		t.Errorf("redirect_uri should be preserved: %s", got)
	}
	if !strings.Contains(got, "code=fp:") {
		t.Errorf("code should be fingerprinted: %s", got)
	}
}

func TestRedactQueryEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("empty query returns empty", func(t *testing.T) {
		t.Parallel()
		if got := RedactQuery(""); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("case insensitive and extra keys extend defaults", func(t *testing.T) {
		t.Parallel()
		raw := "CODE=secret-code&Session_Token=secret-sess&page=2"
		got := RedactQuery(raw, "session_token")

		if strings.Contains(got, "secret-code") || strings.Contains(got, "secret-sess") {
			t.Fatalf("sensitive values leaked: %s", got)
		}
		if !strings.Contains(got, "CODE=fp:") {
			t.Errorf("expected CODE to be fingerprinted: %s", got)
		}
		if !strings.Contains(got, "Session_Token=fp:") {
			t.Errorf("expected Session_Token to be fingerprinted: %s", got)
		}
		if !strings.Contains(got, "page=2") {
			t.Errorf("expected page=2 preserved: %s", got)
		}
	})

	t.Run("repeated sensitive keys are all redacted", func(t *testing.T) {
		t.Parallel()
		got := RedactQuery("token=first-secret&token=second-secret")
		if strings.Contains(got, "first-secret") || strings.Contains(got, "second-secret") {
			t.Fatalf("repeated sensitive values leaked: %s", got)
		}
		if strings.Count(got, "token=fp:") != 2 {
			t.Fatalf("expected 2 fingerprinted tokens, got %q", got)
		}
	})

	t.Run("empty sensitive value stays empty", func(t *testing.T) {
		t.Parallel()
		if got := RedactQuery("code=&client_id=abc"); got != "code=&client_id=abc" {
			t.Fatalf("got %q, want code=&client_id=abc", got)
		}
	})

	t.Run("malformed percent-encoding still redacts secrets", func(t *testing.T) {
		t.Parallel()
		got := RedactQuery("code=mysecret%ZZ&client_id=ok")
		if strings.Contains(got, "mysecret") {
			t.Fatalf("malformed query leaked secret: %s", got)
		}
		if !strings.Contains(got, "code=fp:") || !strings.Contains(got, "client_id=ok") {
			t.Fatalf("unexpected redacted malformed query: %s", got)
		}
	})

	t.Run("deterministic fingerprint allows log correlation", func(t *testing.T) {
		t.Parallel()
		a := RedactQuery("code=same-value")
		b := RedactQuery("code=same-value")
		c := RedactQuery("code=other-value")
		if a != b {
			t.Fatalf("same input should produce same fingerprint: %q vs %q", a, b)
		}
		if a == c {
			t.Fatalf("different inputs should produce different fingerprints: %q", a)
		}
	})

	t.Run("DefaultSensitiveQueryKeys returns defensive copy", func(t *testing.T) {
		t.Parallel()
		k1 := DefaultSensitiveQueryKeys()
		k1[0] = "mutated"
		k2 := DefaultSensitiveQueryKeys()
		if k2[0] == "mutated" {
			t.Fatal("mutating returned slice affected defaults")
		}
	})
}

func TestAccessLogWithOptions(t *testing.T) {
	t.Parallel()

	t.Run("logs redacted query with extra sensitive keys", func(t *testing.T) {
		t.Parallel()
		cap := &captureHandler{}
		log := slog.New(cap)
		h := chain(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}),
			RequestID(),
			AccessLogWithOptions(log, AccessLogOptions{
				LogQuery:           true,
				SensitiveQueryKeys: []string{"otp"},
			}),
		)

		req := httptest.NewRequest(http.MethodGet, "/callback?code=auth-code-123&otp=999999&client_id=web", nil)
		h.ServeHTTP(httptest.NewRecorder(), req)

		recs := cap.byMsg("http access")
		if len(recs) != 1 {
			t.Fatalf("got %d access logs, want 1", len(recs))
		}
		gotQuery, _ := recs[0].attrs["query"].(string)
		if strings.Contains(gotQuery, "auth-code-123") || strings.Contains(gotQuery, "999999") {
			t.Fatalf("sensitive query values leaked into access log: %q", gotQuery)
		}
		if !strings.Contains(gotQuery, "code=fp:") || !strings.Contains(gotQuery, "otp=fp:") || !strings.Contains(gotQuery, "client_id=web") {
			t.Fatalf("unexpected logged query: %q", gotQuery)
		}
	})

	t.Run("omits query attribute when LogQuery is false", func(t *testing.T) {
		t.Parallel()
		cap := &captureHandler{}
		h := AccessLogWithOptions(slog.New(cap), AccessLogOptions{})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x?foo=bar", nil))

		recs := cap.byMsg("http access")
		if len(recs) != 1 {
			t.Fatalf("got %d access logs, want 1", len(recs))
		}
		if _, ok := recs[0].attrs["query"]; ok {
			t.Fatalf("query attribute should be omitted when LogQuery is false")
		}
	})

	t.Run("custom Skip overrides default probe filter", func(t *testing.T) {
		t.Parallel()
		cap := &captureHandler{}
		h := AccessLogWithOptions(slog.New(cap), AccessLogOptions{
			Skip: func(r *http.Request) bool { return r.URL.Path == "/metrics" },
		})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/metrics", nil))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/healthz", nil))

		recs := cap.byMsg("http access")
		if len(recs) != 1 || recs[0].attrs["path"] != "/healthz" {
			t.Fatalf("unexpected logged records: %+v", recs)
		}
	})
}
