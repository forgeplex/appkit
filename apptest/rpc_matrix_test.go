package apptest

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/apperr"
)

func TestRPCMatrixMismatch(t *testing.T) {
	want := RPCExpectation{Status: 200, Calls: []any{[]string{}}, Reply: "expected"}
	for _, tc := range []struct {
		name   string
		change func(*rpcExchange)
	}{
		{"no HTTP", func(x *rpcExchange) { x.statuses = nil }},
		{"retry", func(x *rpcExchange) { x.statuses = append(x.statuses, 200) }},
		{"status", func(x *rpcExchange) { x.statuses[0] = 422 }},
		{"missing dispatch", func(x *rpcExchange) { x.calls = nil }},
		{"duplicate dispatch", func(x *rpcExchange) { x.calls = append(x.calls, x.calls[0]) }},
		{"null instead of empty", func(x *rpcExchange) { x.calls = []any{[]string(nil)} }},
		{"wrong decoded input", func(x *rpcExchange) { x.calls = []any{[]string{"private"}} }},
		{"wrong decoded reply", func(x *rpcExchange) { x.reply = "private" }},
		{"unexpected error", func(x *rpcExchange) { x.err = errors.New("private") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := rpcExchange{statuses: []int{200}, calls: []any{[]string{}}, reply: "expected"}
			if err := got.check(want); err != nil {
				t.Fatal(err)
			}
			tc.change(&got)
			if err := got.check(want); err == nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("mismatch not safely reported: %v", err)
			}
		})
	}
}

func TestRPCMatrixErrors(t *testing.T) {
	want := RPCExpectation{Status: 403, Code: apperr.CodePermissionDenied}
	got := rpcExchange{statuses: []int{403}, err: apperr.PermissionDenied("private")}
	if err := got.check(want); err != nil {
		t.Fatal(err)
	}
	for _, e := range []error{nil, errors.New("private"), apperr.New("OTHER", 403, "private"), apperr.New(apperr.CodePermissionDenied, 401, "private")} {
		got.err = e
		if err := got.check(want); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("error mismatch not safely reported: %v", err)
		}
	}
}

func TestRPCMatrixIndependentTLSCalls(t *testing.T) {
	var created, compared int
	v := RPCVersion{
		Name: "v1",
		Handler: func(observe func(any)) http.Handler {
			created++
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.TLS == nil {
					t.Error("expected TLS")
				}
				observe(nil)
				// Implicit HTTP 200.
			})
		},
		Call: func(ctx context.Context, url string, client *http.Client) (any, error) {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
			if err != nil {
				return nil, err
			}
			resp, err := client.Do(req)
			if err != nil {
				return nil, err
			}
			return nil, resp.Body.Close()
		},
	}
	next := v
	next.Name = "v2"
	CheckRPCMatrix(t, v, next, func(c, s string) RPCExpectation {
		compared++
		return RPCExpectation{Status: 200, Calls: []any{nil}}
	})
	if created != 4 || compared != 4 {
		t.Fatalf("created=%d compared=%d", created, compared)
	}
}
