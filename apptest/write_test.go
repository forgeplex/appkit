package apptest_test

import (
	"context"
	"errors"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apptest"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/tx"
)

func TestInMemoryWrite(t *testing.T) {
	const base, extra = "catalog:update", "catalog:delegate"
	const target = "acme"
	actor := appkit.Actor{UserID: "operator", Perms: []string{base, extra}}
	caller := appkit.WithActor(callctx.With(t.Context(), callctx.Meta{RequestID: "request"}), actor)
	ctx := callctx.With(caller, callctx.Meta{TenantID: target, RequestID: "request"})
	deny := func(context.Context) error { t.Fatal("unexpected authorization"); return nil }
	var saved context.Context
	receipt := errors.New("fixture")
	work := func(tc context.Context, w error) error {
		if !tx.HasTx(tc) || w != receipt {
			t.Fatal("missing test writer")
		}
		saved = context.WithoutCancel(tc)
		for _, bad := range []context.Context{tx.Strip(tc), tx.WithReadAllTenants(tc), tx.With(tc, 1), appkit.WithActor(tc, appkit.Actor{UserID: actor.UserID, Perms: []string{base}})} {
			if err := appkit.RunTenantCommand(caller, bad, target, base, extra, deny); err == nil {
				t.Fatal("altered writer")
			}
		}
		if err := appkit.RunTenantCommand(caller, tc, "other", base, extra, deny); err == nil {
			t.Fatal("changed tenant")
		}
		if err := pgtx.CheckWriter(tc, new(pgtx.Writer)); !errors.Is(err, pgtx.ErrWriterScope) {
			t.Fatal("fixture accepted by SQL sink", err)
		}
		return appkit.RunTenantCommand(caller, tc, target, base, extra, func(context.Context) error { return w })
	}
	if err := apptest.InMemoryWrite(ctx, work, receipt); err != receipt {
		t.Fatal(err)
	}
	if err := appkit.RunTenantCommand(caller, saved, target, base, extra, deny); err == nil {
		t.Fatal("expired callback")
	}
	for _, bad := range []context.Context{tx.With(ctx, 1), tx.WithReadAllTenants(ctx)} {
		if err := apptest.InMemoryWrite(bad, work, receipt); err == nil || err == receipt {
			t.Fatal("accepted ambient scope")
		}
	}
}
