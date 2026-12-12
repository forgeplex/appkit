package outbox

import (
	"encoding/json"
	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/callctx"
	"testing"
)

func TestEventRecipientDoesNotChangeWriterScope(t *testing.T) {
	ctx := callctx.With(t.Context(), callctx.Meta{TenantID: "owner", RequestID: "request"})
	evt := appkit.Event{OmitTenant: true, Meta: map[string]string{callctx.KeyTenantID: "other"}}
	for _, omit := range []bool{true, false} {
		evt.OmitTenant = omit
		raw, err := eventMeta(ctx, evt)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]string
		if err = json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		if got, ok := m[callctx.KeyTenantID]; ok == omit || ok && got != "owner" {
			t.Fatalf("tenant propagation: %q", got)
		}
		if evt.Meta[callctx.KeyTenantID] != "other" || callctx.From(ctx).TenantID != "owner" || m[callctx.KeyRequestID] != "request" {
			t.Fatal("unrelated input changed")
		}
	}
}
