package httpserver

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestObserveResponse(t *testing.T) {
	for _, tt := range []struct {
		name    string
		status  int
		respond func(http.ResponseWriter)
	}{
		{"implicit", 200, func(http.ResponseWriter) {}},
		{"write", 200, func(w http.ResponseWriter) { _, _ = w.Write([]byte("ok")) }},
		{"first final", 403, func(w http.ResponseWriter) { w.WriteHeader(103); w.WriteHeader(403); w.WriteHeader(200) }},
		{"flush", 200, func(w http.ResponseWriter) { w.(http.Flusher).Flush(); w.WriteHeader(400) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequestWithContext(t.Context(), "POST", "/example?excluded=yes", nil)
			calls := 0
			h := ObserveResponse(func(ctx context.Context, e Response) {
				calls++
				if ctx != r.Context() || e != (Response{"POST", "/example", tt.status}) {
					t.Errorf("unexpected event %+v", e)
				}
			})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { tt.respond(w) }))
			h.ServeHTTP(httptest.NewRecorder(), r)
			if calls != 1 {
				t.Fatalf("observations: %d", calls)
			}
		})
	}
}

func TestObserveResponseDoesNotReportSuccessOnPanic(t *testing.T) {
	h := ObserveResponse(func(context.Context, Response) { t.Error("uncompleted request reported") })(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("handler") }))
	defer func() {
		if recover() != "handler" {
			t.Fatal("lost panic")
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
}

type takeoverWriter struct {
	http.ResponseWriter
	conn net.Conn
}

func (w takeoverWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.conn, bufio.NewReadWriter(bufio.NewReader(w.conn), bufio.NewWriter(w.conn)), nil
}

func TestObserveResponseHandsOffConnection(t *testing.T) {
	local, peer := net.Pipe()
	defer local.Close()
	defer peer.Close()
	h := ObserveResponse(func(context.Context, Response) { t.Error("hijacked request reported") })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil || c != local {
			t.Fatalf("connection handoff: %v", err)
		}
	}))
	h.ServeHTTP(takeoverWriter{httptest.NewRecorder(), local}, httptest.NewRequest("GET", "/", nil))
}
