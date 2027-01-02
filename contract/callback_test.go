package contract_test

import (
	"context"
	"testing"
	"time"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract"
	"github.com/forgeplex/appkit/tx"
)

func TestCallbackContext(t *testing.T) {
	if c, err := contract.CallbackContext(t.Context()); c != nil || !apperr.Is(err, apperr.CodeTxBoundary) {
		t.Fatal(c, err)
	}
	handle := new(int)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	ctx = callctx.With(ctx, callctx.Meta{TenantID: "a"})
	ctx = tx.With(context.WithValue(ctx, reqKey{}, handle), handle)
	for _, in := range []context.Context{ctx, tx.WithReadAllTenants(ctx)} {
		c, err := contract.CallbackContext(in)
		if err != nil || !tx.HasTx(c) || tx.Value(c) == handle || c.Value(reqKey{}) != nil || callctx.From(c).TenantID != "a" || tx.ReadsAllTenants(c) != tx.ReadsAllTenants(in) {
			t.Fatal("invalid callback boundary", err)
		}
		got, ok := c.Deadline()
		want, _ := ctx.Deadline()
		if !ok || !got.Equal(want) {
			t.Fatal("lost deadline")
		}
		_, err = contract.Call(c, "test", "nested", 0, func(context.Context) (int, error) { t.Fatal("nested call"); return 0, nil })
		if !apperr.Is(err, apperr.CodeTxBoundary) {
			t.Fatal(err)
		}
	}
	c, _ := contract.CallbackContext(ctx)
	cancel()
	if c.Err() != context.Canceled || tx.Value(ctx) != handle {
		t.Fatal("cancellation or parent transaction changed")
	}
}
