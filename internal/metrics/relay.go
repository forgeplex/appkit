package metrics

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const AttrOutboxStage = "appkit.outbox.stage"

// RelayEvents counts messages at each stage, including individual publish
// attempts. Neither topic nor schema is needed to distinguish the stages.
func RelayEvents(ctx context.Context, stage, outcome string, n int64) {
	if n <= 0 {
		return
	}
	switch stage {
	case "claim", "decode", "publish", "mark", "delete", "retry", "dead", "release":
	default:
		stage = OutcomeOther
	}
	switch outcome {
	case OutcomeOK, OutcomeError, OutcomeCanceled, OutcomeTimeout, "started", "panic", "lease_lost":
	default:
		outcome = OutcomeOther
	}
	inst().relay.Add(ctx, n, metric.WithAttributes(
		attribute.String(AttrOutboxStage, stage),
		attribute.String(AttrOutcome, outcome),
	))
}

// RelaySettlement accounts for each requested row once. An Exec error
// leaves the commit outcome unconfirmed, even if a row count was returned.
// Otherwise the token fence splits a partial batch into applied and lost.
func RelaySettlement(ctx context.Context, stage string, requested, affected int64, err error) {
	if err != nil {
		RelayEvents(ctx, stage, OutcomeError, requested)
		return
	}
	RelayEvents(ctx, stage, OutcomeOK, affected)
	RelayEvents(ctx, stage, "lease_lost", requested-affected)
}
