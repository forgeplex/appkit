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
