package metrics

import "testing"

func TestRelayAttributes(t *testing.T) {
	RelayEvents(t.Context(), "schema-secret", "cause-secret", 1)
	rows := attrsOf(t, find(t, collect(t), "appkit.outbox.relay.events"))
	if !hasAttrs(rows, map[string]string{AttrOutboxStage: OutcomeOther, AttrOutcome: OutcomeOther}) {
		t.Fatalf("unbounded labels: %v", rows)
	}
}
