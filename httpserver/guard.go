package httpserver

import (
	"context"
	"log/slog"
	"net/http"
)

// RequestGuard runs after the base chain. Return the request context to
// continue, or write the rejection and return nil. The guard never receives
// the downstream handler.
type RequestGuard func(http.ResponseWriter, *http.Request) context.Context

// Guarded is used by the generated embedded HTTP constructor.
func Guarded(log *slog.Logger, check RequestGuard) []func(http.Handler) http.Handler {
	return append(Base(log), func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if check == nil {
				http.Error(w, "missing request guard", http.StatusInternalServerError)
				return
			}
			ctx := check(w, r)
			if ctx != nil {
				next.ServeHTTP(w, r.WithContext(ctx))
			}
		})
	})
}
