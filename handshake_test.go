package appkit

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/forgeplex/appkit/callctx"
)

func TestHandshakeSingleUse(t *testing.T) {
	a := Actor{UserID: "user", TenantID: "tenant"}
	ctx := WithActor(callctx.With(t.Context(), callctx.Meta{TenantID: a.TenantID}), a)
	permit := &handshakePermit{operation: "catalog.HandshakeStart", user: a.UserID, tenant: a.TenantID}
	ctx = context.WithValue(ctx, handshakeKey{}, permit)
	if ConsumeHandshake(ctx, "catalog.HandshakeFinish") == nil || ConsumeHandshake(WithActor(ctx, Actor{UserID: "other", TenantID: a.TenantID}), permit.operation) == nil || ConsumeHandshake(callctx.With(ctx, callctx.Meta{TenantID: "other"}), permit.operation) == nil {
		t.Fatal("unrelated call")
	}
	var winners atomic.Int32
	var group sync.WaitGroup
	for range 16 {
		group.Go(func() {
			if ConsumeHandshake(ctx, permit.operation) == nil {
				winners.Add(1)
			}
		})
	}
	group.Wait()
	if winners.Load() != 1 {
		t.Fatal(winners.Load())
	}
	if ConsumeConfirmation(ctx, permit.operation) == nil {
		t.Fatal("handshake used as command approval")
	}
}
