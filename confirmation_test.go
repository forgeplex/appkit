package appkit

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/forgeplex/appkit/callctx"
)

func TestCommandConfirmationPreflight(t *testing.T) {
	const op = "records.CloseRecord"
	user := ExposeOperations(OperationBinding{Operation: op, Audience: "user"})
	valid := ConfirmCommands("close_record", func(context.Context, ConfirmationRequest) error {
		t.Fatal("verifier called during preflight")
		return nil
	})
	for _, tc := range []struct {
		name    string
		pass    bool
		options []Option
	}{
		{"hidden", true, nil},
		{"selected", true, []Option{user, valid}},
		{"missing", false, []Option{user}},
		{"nil", false, []Option{user, ConfirmCommands("close_record", nil)}},
		{"other", false, []Option{user, ConfirmCommands("other", func(context.Context, ConfirmationRequest) error { return nil })}},
		{"duplicate", false, []Option{user, valid, valid}},
		{"service", false, []Option{ExposeOperations(OperationBinding{Operation: op, Audience: "service"}), valid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := false
			m := ModuleFunc("records", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "records:close", Name: "close", Category: "records"})
				r.CommandConfirmation("CloseRecord", "close_record")
				r.MountOperation("CloseRecord", "POST /records/v1/closed", "records:close", http.NotFoundHandler())
				r.Setup(func(context.Context) error { setup = true; return nil })
				return nil
			})
			app := New([]Module{m}, append([]Option{Security(SecurityMixed)}, tc.options...)...)
			if err := app.BuildHandlers(t.Context()); (err == nil) != tc.pass || setup != tc.pass {
				t.Fatalf("setup=%v err=%v", setup, err)
			}
		})
	}
}

func TestCommandConfirmationOnce(t *testing.T) {
	const op = "records.CloseRecord"
	actor := Actor{UserID: "u", TenantID: "t"}
	ctx := WithActor(callctx.With(t.Context(), callctx.Meta{TenantID: "t"}), actor)
	checks := 0
	confirm := CommandConfirmation{operation: op, verify: func(ctx context.Context, r ConfirmationRequest) error {
		checks++
		if fmt.Sprintf("%v %#v", r, r) != "[REDACTED] [REDACTED]" {
			t.Error("request should be redacted")
		}
		return nil
	}}
	for _, ids := range [][]string{nil, {""}, {"a", "b"}, {"a,b"}} {
		r := httptest.NewRequest("POST", "/records/v1/closed", nil).WithContext(ctx)
		for _, id := range ids {
			r.Header.Add("X-Action-Auth-ID", id)
		}
		if _, err := confirm.Confirm(r, nil); err == nil {
			t.Fatal("accepted missing or ambiguous confirmation")
		}
	}
	r := httptest.NewRequest("POST", "/records/v1/closed", nil).WithContext(ctx)
	r.Header.Set("X-Action-Auth-ID", "value")
	approved, err := confirm.Confirm(r, nil)
	if err != nil || checks != 1 {
		t.Fatal(err, checks)
	}
	if ConsumeConfirmation(approved, "another.Operation") == nil {
		t.Fatal("wrong operation")
	}
	if ConsumeConfirmation(WithActor(approved, Actor{TenantID: "t", UserID: "other"}), op) == nil {
		t.Fatal("wrong actor")
	}
	if ConsumeConfirmation(callctx.With(approved, callctx.Meta{TenantID: "other"}), op) == nil {
		t.Fatal("wrong tenant")
	}
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if ConsumeConfirmation(approved, op) == nil {
				admitted.Add(1)
			}
		})
	}
	wg.Wait()
	if admitted.Load() != 1 {
		t.Fatal("authorized calls", admitted.Load())
	}
}
