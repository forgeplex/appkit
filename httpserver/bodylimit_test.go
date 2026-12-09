package httpserver

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMaxBodyBytes(t *testing.T) {
	t.Parallel()

	t.Run("rejects declared Content-Length over limit before handler", func(t *testing.T) {
		t.Parallel()
		called := false
		h := MaxBodyBytes(8)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusNoContent)
		}))

		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("123456789"))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", rec.Code)
		}
		if called {
			t.Fatal("oversized request must not enter handler")
		}
	})

	t.Run("enforces MaxBytesReader on streaming body with unknown Content-Length", func(t *testing.T) {
		t.Parallel()
		var readErr error
		h := MaxBodyBytes(8)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, readErr = io.ReadAll(r.Body)
			if readErr != nil {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodPost, "/", io.NopCloser(strings.NewReader("123456789")))
		req.ContentLength = -1
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", rec.Code)
		}
		var maxErr *http.MaxBytesError
		if !errors.As(readErr, &maxErr) {
			t.Fatalf("expected *http.MaxBytesError, got %v", readErr)
		}
		if maxErr.Limit != 8 {
			t.Fatalf("MaxBytesError.Limit = %d, want 8", maxErr.Limit)
		}
	})

	t.Run("allows body at exact limit", func(t *testing.T) {
		t.Parallel()
		var body string
		h := MaxBodyBytes(8)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("unexpected read error: %v", err)
			}
			body = string(b)
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("12345678"))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if body != "12345678" {
			t.Fatalf("body = %q, want 12345678", body)
		}
	})

	t.Run("non-positive limit is a no-op", func(t *testing.T) {
		t.Parallel()
		for _, limit := range []int64{0, -10} {
			var body string
			h := MaxBodyBytes(limit)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				body = string(b)
				w.WriteHeader(http.StatusOK)
			}))
			req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("unlimited payload"))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || body != "unlimited payload" {
				t.Fatalf("limit=%d: status=%d body=%q", limit, rec.Code, body)
			}
		}
	})

	t.Run("nil request body does not panic", func(t *testing.T) {
		t.Parallel()
		h := MaxBodyBytes(8)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Body = nil
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
	})
}
