package outbound

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit/apperr"
)

func TestDoJSON(t *testing.T) {
	type reply struct {
		ID  string `json:"id"`
		Seq any    `json:"seq"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != `{"amount":"100.01"}` || r.Method != http.MethodPost {
			t.Errorf("request = %s %s, err = %v", r.Method, body, err)
		}
		if r.Header.Get("Accept") != "application/json" || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("Idempotency-Key") != "first" || r.Header.Get("Baggage") != "" || r.UserAgent() != "test-client" {
			t.Errorf("request headers = %v", r.Header)
		}
		w.Header().Set("X-Request-ID", "r1")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"ok","seq":9007199254740993}`)
	}))
	defer srv.Close()
	client := safeDevClient(t, srv, SafeOptions{UserAgent: "test-client"})
	headers := http.Header{"Idempotency-Key": {"first"}, "Baggage": {"private"}}
	got, err := DoJSON[reply](t.Context(), client, JSONRequest{
		Method: http.MethodPost, URL: srv.URL, Header: headers,
		Body: map[string]string{"amount": "100.01"},
	})
	if err != nil || got.StatusCode != http.StatusCreated || got.Header.Get("X-Request-ID") != "r1" ||
		got.Body.ID != "ok" || got.Body.Seq != json.Number("9007199254740993") {
		t.Fatalf("DoJSON = %+v, %v", got, err)
	}
	if len(headers) != 2 || headers.Get("Baggage") != "private" {
		t.Fatalf("modified caller headers: %v", headers)
	}
}

func TestDoJSONResponse(t *testing.T) {
	unavailable := apperr.Unavailable(nil)
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		limit   int64
		wantErr error
	}{
		{"no content", 204, "", 0, nil},
		{"empty", 200, "", 0, unavailable},
		{"null", 200, " null ", 0, unavailable},
		{"malformed", 200, "{private", 0, unavailable},
		{"trailing", 200, "{}{}", 0, unavailable},
		{"partial decode", 200, `{"id":"private","n":"invalid"}`, 0, unavailable},
		{"failure", 429, `{"id":"private"}`, 0, unavailable},
		{"exact limit", 200, "{}", 2, nil},
		{"oversized valid prefix", 200, "{} ", 2, ErrResponseTooLarge},
		{"oversized error", 503, "private", 2, ErrResponseTooLarge},
		{"default limit", 200, "{}" + strings.Repeat(" ", 1<<20), 0, ErrResponseTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Content-Type") != "" {
					t.Errorf("unexpected request: %v, %v", r.Method, r.Header)
				}
				w.Header().Set("Content-Encoding", "gzip")
				w.WriteHeader(tc.status)
				if tc.status != http.StatusNoContent {
					z := gzip.NewWriter(w)
					_, _ = io.WriteString(z, tc.body)
					_ = z.Close()
				}
			}))
			defer srv.Close()
			client := safeDevClient(t, srv, SafeOptions{MaxBodyBytes: tc.limit})
			type reply struct {
				ID string
				N  int
			}
			got, err := DoJSON[reply](t.Context(), client, JSONRequest{URL: srv.URL + "?q=private"})
			if !errors.Is(err, tc.wantErr) || got.StatusCode != tc.status || got.Body != (reply{}) {
				t.Fatalf("DoJSON = %+v, %v", got, err)
			}
			if err != nil && (!apperr.Is(err, apperr.CodeUnavailable) || strings.Contains(err.Error(), "private")) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestExecuteRetainsStatusAndMetrics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "declined")
	}))
	defer srv.Close()
	client := safeDevClient(t, srv, SafeOptions{})
	before := outboundRequestCount(t, "4xx", "error")
	got, err := client.Execute(mustRequest(t, http.MethodGet, srv.URL), nil)
	if err != nil || got.StatusCode != http.StatusForbidden || string(got.Body) != "declined" {
		t.Fatalf("Execute = %+v, %v", got, err)
	}
	if count := outboundRequestCount(t, "4xx", "error"); count != before+1 {
		t.Fatalf("4xx error observations = %d, want 1", count-before)
	}
}

func TestDoJSONRejectsInvalidInputAndFiltersRedirect(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, "/next", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	client := safeDevClient(t, srv, SafeOptions{MaxRedirects: 1})
	for _, req := range []JSONRequest{
		{URL: srv.URL, Body: json.RawMessage("private")},
		{URL: "http://%private"},
	} {
		_, err := DoJSON[string](t.Context(), client, req)
		if !apperr.Is(err, apperr.CodeInvalidArgument) || strings.Contains(err.Error(), "private") {
			t.Fatalf("invalid input error = %v", err)
		}
	}
	hops := 0
	_, err := DoJSON[string](t.Context(), client, JSONRequest{URL: srv.URL, HostFilter: func(string) error {
		hops++
		if hops > 1 {
			return errors.New("redirect denied")
		}
		return nil
	}})
	if !apperr.Is(err, apperr.CodePermissionDenied) || hops != 2 || calls.Load() != 1 {
		t.Fatalf("filter hops = %d, calls = %d, err = %v", hops, calls.Load(), err)
	}
	_, err = DoJSON[string](t.Context(), client, JSONRequest{Method: http.MethodPost, URL: srv.URL, Body: "write"})
	if err == nil || calls.Load() != 2 {
		t.Fatalf("write redirected: calls = %d, err = %v", calls.Load(), err)
	}
}

func TestDoJSONDoesNotReplayAmbiguousWrite(t *testing.T) {
	for name, body := range map[string]any{"empty": nil, "payload": "write"} {
		t.Run(name, func(t *testing.T) {
			var writes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				_, _ = io.Copy(io.Discard, r.Body)
				writes.Add(1)
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close() // Acknowledgment lost after consuming the write.
			}))
			defer srv.Close()
			client := safeDevClient(t, srv, SafeOptions{})
			if _, err := DoJSON[string](t.Context(), client, JSONRequest{URL: srv.URL}); err != nil {
				t.Fatal(err)
			}
			var reused atomic.Bool
			ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
				GotConn: func(info httptrace.GotConnInfo) { reused.Store(info.Reused) },
			})
			_, err := DoJSON[string](ctx, client, JSONRequest{
				Method: http.MethodPost, URL: srv.URL + "?q=private", Body: body,
				Header: http.Header{"Idempotency-Key": {"first"}},
			})
			if !reused.Load() || writes.Load() != 1 || !apperr.Is(err, apperr.CodeUnavailable) || strings.Contains(err.Error(), "private") {
				t.Fatalf("reused = %t, writes = %d, err = %v", reused.Load(), writes.Load(), err)
			}
		})
	}
}

func TestDoJSONPreservesCancellationAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	client := safeDevClient(t, srv, SafeOptions{Timeout: 100 * time.Millisecond})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := DoJSON[string](ctx, client, JSONRequest{URL: srv.URL})
	if !errors.Is(err, context.Canceled) || !apperr.Is(err, apperr.CodeUnavailable) {
		t.Fatalf("canceled call: %v", err)
	}
	_, err = DoJSON[string](t.Context(), client, JSONRequest{URL: srv.URL})
	if !errors.Is(err, context.DeadlineExceeded) || !apperr.Is(err, apperr.CodeUnavailable) {
		t.Fatalf("timeout reading body: %v", err)
	}
}
