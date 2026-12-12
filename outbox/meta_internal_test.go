package outbox

import (
	"encoding/json"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/callctx"
)

func TestEventMetaSnapshotsWithoutMutatingCaller(t *testing.T) {
	ctx := callctx.With(t.Context(), callctx.Meta{RequestID: "r1", TenantID: "acme"})
	mine := map[string]string{"source": "csv"}
	raw, err := eventMeta(ctx, appkit.Event{Topic: "ledger.posted.v1", Meta: mine})
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	m := callctx.FromMap(got)
	if m.RequestID != "r1" || m.TenantID != "acme" || got["source"] != "csv" || len(mine) != 1 || mine["source"] != "csv" {
		t.Fatalf("event metadata=%v input=%v", got, mine)
	}
}
