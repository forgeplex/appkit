package httpserver

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequestGuard(t *testing.T) {
	type key struct{}
	for _, tc := range []struct {
		guard  RequestGuard
		status int
	}{
		{nil, 500},
		{func(w http.ResponseWriter, r *http.Request) context.Context { w.WriteHeader(403); return nil }, 403},
		{func(w http.ResponseWriter, r *http.Request) context.Context {
			return context.WithValue(r.Context(), key{}, true)
		}, 204},
	} {
		var calls int
		var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Context().Value(key{}) != true {
				t.Error("missing context")
			}
			w.WriteHeader(204)
		})
		chain := Guarded(slog.New(slog.DiscardHandler), tc.guard)
		for i := len(chain) - 1; i >= 0; i-- {
			h = chain[i](h)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		if w.Code != tc.status || calls > 1 || (calls == 1) != (tc.status == 204) {
			t.Fatalf("status %d, calls %d", w.Code, calls)
		}
	}
}
