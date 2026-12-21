package metrics

import "testing"

func TestExecutionLabelsBounded(t *testing.T) {
	JobExecution(t.Context(), "private-user", "customer-key", "external-address")
	got := attrsOf(t, find(t, collect(t), "appkit.job.execution"))
	if !hasAttrs(got, map[string]string{AttrJobSource: OutcomeOther, AttrJobStage: OutcomeOther, AttrOutcome: OutcomeOther}) {
		t.Fatal(got)
	}
}
