package apperronly_test

import (
	"github.com/forgeplex/appkit/lint/apperronly"
	"golang.org/x/tools/go/analysis/analysistest"
	"testing"
)

func TestAnalyzer(t *testing.T) {
	if err := apperronly.Analyzer.Flags.Set("scope", "^domain$"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = apperronly.Analyzer.Flags.Set("scope", "") })
	analysistest.Run(t, analysistest.TestData(), apperronly.Analyzer, "domain")
}
