package apptest_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apptest"
	"github.com/forgeplex/appkit/callctx"
)

func TestUserConfirmation(t *testing.T) {
	const op = "catalog.Save"
	for _, tc := range []struct{ scope, tenant string }{{"tenant", "shop"}, {"platform", ""}} {
		t.Run(tc.scope, func(t *testing.T) {
			denied := errors.New("missing approval")
			c := apptest.UserConfirmation(t, op, tc.scope, func(_ context.Context, r appkit.ConfirmationRequest) error {
				if r.Operation != op || r.ID != "approved" || r.RequestURI != "/catalog/v1/items" || string(r.Body) != "{}" {
					return denied
				}
				return nil
			})
			req := httptest.NewRequestWithContext(t.Context(), "POST", "/catalog/v1/items", nil)
			req.Header.Set("X-Action-Auth-ID", "approved")
			if _, err := c.Confirm(req, []byte("{}")); err == nil {
				t.Fatal("missing actor")
			}
			ctx := callctx.With(t.Context(), callctx.Meta{TenantID: tc.tenant})
			req = req.WithContext(appkit.WithActor(ctx, appkit.Actor{UserID: "alice", TenantID: tc.tenant}))
			if _, err := c.Confirm(req, nil); !errors.Is(err, denied) {
				t.Fatal("verifier skipped", err)
			}
			approved, err := c.Confirm(req, []byte("{}"))
			if err != nil {
				t.Fatal(err)
			}
			if appkit.ConsumeConfirmation(approved, op) != nil || appkit.ConsumeConfirmation(approved, op) == nil {
				t.Fatal("expected one use")
			}
		})
	}
}

func TestConfirmRequest(t *testing.T) {
	const op = "catalog.Change"
	const target = "/catalog/v1/items/a%2Fb?rev=3"
	denied := errors.New("confirmation denied")
	calls := 0
	verifier := apptest.UserConfirmation(t, op, "tenant", func(_ context.Context, r appkit.ConfirmationRequest) error {
		calls++
		if r.Operation != op || r.ID != "action" || r.Method != "PUT" || r.RequestURI != target || string(r.Body) != "payload" {
			return denied
		}
		r.Body[0] = 'X'
		return nil
	})
	ctx := callctx.With(t.Context(), callctx.Meta{TenantID: "shop"})
	actor := func(id string) context.Context {
		return appkit.WithActor(ctx, appkit.Actor{UserID: "alice", TenantID: id})
	}
	payload := []byte("payload")
	for _, invalid := range []context.Context{ctx, actor("other")} {
		if _, err := apptest.ConfirmRequest(invalid, verifier, "PUT", target, "action", payload); err == nil {
			t.Fatal("unauthorized actor")
		}
	}
	for _, tc := range [][3]string{{"", target, "action"}, {"BAD METHOD", target, "action"}, {"PUT", "https://invalid.example/path", "action"}, {"PUT", "/path#fragment", "action"}, {"PUT", target, ""}} {
		if _, err := apptest.ConfirmRequest(actor("shop"), verifier, tc[0], tc[1], tc[2], payload); err == nil {
			t.Fatal("invalid request", tc)
		}
	}
	if calls != 0 {
		t.Fatal("unexpected verifier call")
	}
	if _, err := apptest.ConfirmRequest(actor("shop"), verifier, "PUT", target, "action", nil); !errors.Is(err, denied) {
		t.Fatal("lost verifier error", err)
	}
	confirmed, err := apptest.ConfirmRequest(actor("shop"), verifier, "PUT", target, "action", payload)
	if err != nil || calls != 2 || string(payload) != "payload" {
		t.Fatal(err, calls, string(payload))
	}
	if appkit.ConsumeConfirmation(confirmed, op) != nil || appkit.ConsumeConfirmation(confirmed, op) == nil {
		t.Fatal("expected one use")
	}
}
