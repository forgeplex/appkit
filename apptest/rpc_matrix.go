package apptest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgeplex/appkit/apperr"
)

// RPCVersion adapts one compiled unary SDK and its server. Name identifies
// the package/version in test output. Use test-only credentials and fixtures.
//
// Call must use the provided TLS endpoint and HTTP client for one SDK call.
// Return a comparable projection of the decoded reply and the original error.
// Handler must build a fresh handler for the pair, including any middleware.
// Its service calls observe once per business invocation, with a snapshot of
// the decoded input. Never call observe from the HTTP middleware itself.
type RPCVersion struct {
	Name    string
	Call    func(ctx context.Context, baseURL string, client *http.Client) (any, error)
	Handler func(observe func(any)) http.Handler
}

// RPCExpectation describes one actual HTTP exchange. Status is mandatory.
// Code is required for non-2xx responses. On success Reply is compared
// exactly. Calls lists the decoded inputs in invocation order. A nil or empty
// Calls means no invocation. Use []any{nil} for one call without input.
// Inside projections nil and present-empty slices compare differently.
type RPCExpectation struct {
	Status int
	Code   string
	Reply  any
	Calls  []any
}

// CheckRPCMatrix runs four isolated HTTPS subtests using both supplied
// versions as client and as server. The expectation must explicitly cover
// each pair. A request rejected before dispatch still needs a real HTTP
// status. A missing exchange or an unexpected retry fails the test.
// Neither request bodies, reply values nor client error text are logged.
func CheckRPCMatrix(t *testing.T, base, candidate RPCVersion, want func(client, server string) RPCExpectation) {
	t.Helper()
	versions := []RPCVersion{base, candidate}
	if want == nil || base.Name == candidate.Name {
		t.Fatal("RPC matrix needs distinct versions and expectations")
	}
	for _, v := range versions {
		if strings.TrimSpace(v.Name) == "" || v.Call == nil || v.Handler == nil {
			t.Fatal("RPC matrix needs a name, client and handler for each version")
		}
	}
	for _, client := range versions {
		for _, server := range versions {
			t.Run("client-"+client.Name+"/server-"+server.Name, func(t *testing.T) {
				expected := want(client.Name, server.Name)
				if expected.Status < 200 || expected.Status > 599 || (expected.Status >= 300) != (expected.Code != "") {
					t.Fatal("missing or inconsistent expected HTTP status and error code")
				}
				var got rpcExchange
				handler := server.Handler(func(value any) {
					got.mu.Lock()
					defer got.mu.Unlock()
					got.calls = append(got.calls, value)
				})
				if handler == nil {
					t.Fatal("nil RPC handler")
				}
				got.run(t.Context(), handler, client.Call)
				if err := got.check(expected); err != nil {
					t.Error(err)
				} else {
					t.Logf("HTTP %d, business calls=%d, code=%q, decoded projections matched", expected.Status, len(expected.Calls), expected.Code)
				}
			})
		}
	}
}

type rpcExchange struct {
	mu       sync.Mutex
	statuses []int
	calls    []any
	reply    any
	err      error
}

func (x *rpcExchange) run(ctx context.Context, handler http.Handler, call func(context.Context, string, *http.Client) (any, error)) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Count arrivals before dispatch. A handler that aborts mid-call
		// must not disappear from the record if a client retries.
		x.mu.Lock()
		index := len(x.statuses)
		x.statuses = append(x.statuses, 0)
		x.mu.Unlock()
		rw := &rpcWriter{ResponseWriter: w}
		handler.ServeHTTP(rw, r)
		if rw.status == 0 {
			rw.status = http.StatusOK
		}
		x.mu.Lock()
		x.statuses[index] = rw.status
		x.mu.Unlock()
	}))
	defer srv.Close() // wait for the handlers before comparing observations
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	x.reply, x.err = call(ctx, srv.URL, srv.Client())
}

func (x *rpcExchange) check(want RPCExpectation) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	switch {
	case len(x.statuses) != 1:
		return fmt.Errorf("RPC matrix expected one HTTP request, got %d", len(x.statuses))
	case x.statuses[0] != want.Status:
		return fmt.Errorf("RPC matrix HTTP status %d, want %d", x.statuses[0], want.Status)
	case len(x.calls) != len(want.Calls):
		return fmt.Errorf("RPC matrix service calls %d, want %d", len(x.calls), len(want.Calls))
	case !slices.EqualFunc(x.calls, want.Calls, reflect.DeepEqual):
		return errors.New("RPC matrix decoded request mismatch")
	case want.Code != "":
		var appErr *apperr.Error
		if !errors.As(x.err, &appErr) || appErr == nil || appErr.Code() != want.Code || appErr.Status() != want.Status {
			return errors.New("RPC matrix client error code or status mismatch")
		}
	case x.err != nil:
		return errors.New("RPC matrix unexpected client error")
	case !reflect.DeepEqual(x.reply, want.Reply):
		return errors.New("RPC matrix decoded reply mismatch")
	}
	return nil
}

type rpcWriter struct {
	http.ResponseWriter
	status int
}

func (w *rpcWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *rpcWriter) WriteHeader(code int) {
	if w.status == 0 && code >= 200 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *rpcWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}
