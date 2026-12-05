package sqlstatic_test

import (
	"github.com/forgeplex/appkit/lint/sqlstatic"
	"golang.org/x/tools/go/analysis/analysistest"
	"testing"
)

func TestAnalyzer(t *testing.T) {
	if err := sqlstatic.Analyzer.Flags.Set("scope", "^domain$"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlstatic.Analyzer.Flags.Set("scope", "") })
	analysistest.Run(t, analysistest.TestData(), sqlstatic.Analyzer, "domain")
}
