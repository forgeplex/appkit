package httpserver

import (
	"bufio"
	"context"
	"net"
	"net/http"
)

// Response contains the request dimensions and final status for a completed
// HTTP exchange. Path is unbounded input and must not be used as a metric label.
type Response struct {
	Method string
	Path   string
	Status int
}

// ObserveResponse is installed by the generated postgres target. The callback
// gets neither the writer nor a continuation. Panics unwind to the outer
// recovery chain. A hijacked connection has no observable final HTTP status.
func ObserveResponse(observe func(context.Context, Response)) func(http.Handler) http.Handler {
	if observe == nil {
		panic("httpserver: missing response observer")
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			event := Response{Method: r.Method, Path: r.URL.Path}
			sw := &observationWriter{statusWriter: statusWriter{ResponseWriter: w}}
			next.ServeHTTP(sw, r)
			if sw.hijacked {
				return
			}
			event.Status = sw.status
			if event.Status == 0 {
				event.Status = http.StatusOK
			}
			observe(r.Context(), event)
		})
	}
}

type observationWriter struct {
	statusWriter
	hijacked bool
}

func (w *observationWriter) WriteHeader(code int) {
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	w.statusWriter.WriteHeader(code)
}
func (w *observationWriter) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if err == nil && w.status == 0 {
		w.status = http.StatusOK
	}
	return err
}
func (w *observationWriter) Flush() { _ = w.FlushError() }
func (w *observationWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := w.statusWriter.Hijack()
	if err == nil {
		w.hijacked = true
	}
	return conn, rw, err
}
