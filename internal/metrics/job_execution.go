package metrics

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	AttrJobSource = "appkit.job.source"
	AttrJobStage  = "appkit.job.stage"
)

// JobExecution counts one observed stage result, not a scheduler round.
// There is deliberately no task identifier, callback detail or free-form tag.
func JobExecution(ctx context.Context, source, stage, outcome string) {
	switch source {
	case "caller", "scheduler":
	default:
		source = OutcomeOther
	}
	switch stage {
	case "decision", "claim", "dispatch", "verify", "save", "recover":
	default:
		stage = OutcomeOther
	}
	switch outcome {
	case "not_due", "terminal", "invalid", "conflict", OutcomeError, OutcomeCanceled, OutcomeTimeout,
		"unknown", "succeeded", "safe_to_retry", "permanent_failure",
		"checking", "complete", "ready", "dead":
	default:
		outcome = OutcomeOther
	}
	inst().jobStage.Add(ctx, 1, metric.WithAttributes(
		attribute.String(AttrJobSource, source),
		attribute.String(AttrJobStage, stage),
		attribute.String(AttrOutcome, outcome),
	))
}
